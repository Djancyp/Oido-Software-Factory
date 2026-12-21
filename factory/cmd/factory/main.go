package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/api"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/files"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/syncer"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/triage"
)

func main() {
	if err := run(); err != nil {
		slog.Error("factory stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	addr := ":" + envOr("PORT", "8080")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return err
	}

	sync, err := newSyncer(pool)
	if err != nil {
		return err
	}
	if sync != nil {
		go sync.Run(ctx)
		go sync.Consume(ctx, os.Getenv("AMQP_URL"))
	}

	tri, err := newTriage(pool)
	if err != nil {
		return err
	}
	if tri != nil {
		go tri.Run(ctx)
	}

	retention, err := strconv.Atoi(envOr("AUDIT_RETENTION_MONTHS", "13"))
	if err != nil || retention < 0 {
		return fmt.Errorf("AUDIT_RETENTION_MONTHS must be a whole number of months (0 = keep all): %q", os.Getenv("AUDIT_RETENTION_MONTHS"))
	}
	reauth, err := time.ParseDuration(envOr("REAUTH_MAX_AGE", api.DefaultReauthMaxAge.String()))
	if err != nil || reauth < time.Second {
		return fmt.Errorf("REAUTH_MAX_AGE must be a duration of at least 1s, like 8h or 30m: %q", os.Getenv("REAUTH_MAX_AGE"))
	}
	fs, err := newFiles(ctx)
	if err != nil {
		return err
	}
	apiSrv := &api.Server{Q: store.New(pool), DB: pool, Sync: sync, Triage: tri, Files: fs, AuditRetentionMonths: retention, ReauthMaxAge: reauth}
	go apiSrv.ReapClaims(ctx)
	go apiSrv.Listen(ctx, pool)
	mux := http.NewServeMux()
	mux.Handle("/", apiSrv.Routes())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			http.Error(w, "db down", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})

	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	// Agents (bearer tokens) on their own listener: only /agent/* is served
	// there, so a token or a spoofed X-User-Id can't reach owner routes.
	agentAddr := ":" + envOr("AGENT_PORT", "8082")
	agentSrv := &http.Server{Addr: agentAddr, Handler: apiSrv.AgentRoutes(), ReadHeaderTimeout: 5 * time.Second}

	errCh := make(chan error, 2)
	go func() {
		slog.Info("factory listening", "addr", addr)
		errCh <- srv.ListenAndServe()
	}()
	go func() {
		slog.Info("agent API listening", "addr", agentAddr)
		errCh <- agentSrv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return errors.Join(srv.Shutdown(shutdownCtx), agentSrv.Shutdown(shutdownCtx))
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// newSyncer enables GitHub issue sync (docs/architecture/github-issues.md)
// when AMQP_URL, GATEWAY_INTERNAL_URL and INTERNAL_TOKEN_FILE are all set.
func newSyncer(pool *pgxpool.Pool) (*syncer.Syncer, error) {
	amqpURL, gw, file := os.Getenv("AMQP_URL"), os.Getenv("GATEWAY_INTERNAL_URL"), os.Getenv("INTERNAL_TOKEN_FILE")
	if amqpURL == "" || gw == "" || file == "" {
		slog.Warn("AMQP_URL, GATEWAY_INTERNAL_URL or INTERNAL_TOKEN_FILE not set: GitHub issue sync disabled")
		return nil, nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("INTERNAL_TOKEN_FILE: %w", err)
	}
	httpc := &http.Client{Timeout: 15 * time.Second}
	return syncer.New(pool, &github.Client{
		API:    envOr("GITHUB_API_URL", "https://api.github.com"),
		HTTP:   httpc,
		Tokens: &github.Tokens{GatewayURL: gw, Secret: strings.TrimSpace(string(b)), HTTP: httpc},
	}), nil
}

// newTriage enables ticket triage (docs/architecture/triage.md) when
// TRIAGE_KEY_FILE (master key sealing projects' TypeSafe keys) is set.
func newTriage(pool *pgxpool.Pool) (*triage.Service, error) {
	file := os.Getenv("TRIAGE_KEY_FILE")
	if file == "" {
		slog.Warn("TRIAGE_KEY_FILE not set: ticket triage disabled")
		return nil, nil
	}
	keys, err := triage.LoadSealer(file)
	if err != nil {
		return nil, fmt.Errorf("TRIAGE_KEY_FILE: %w", err)
	}
	return &triage.Service{
		DB: pool, Q: store.New(pool), Keys: keys,
		TS: &triage.Client{BaseURL: envOr("TYPESAFE_API_URL", "https://api.typesafe.ai"), HTTP: &http.Client{Timeout: 60 * time.Second}},
	}, nil
}

// newFiles enables project files (docs/architecture/files.md) when
// S3_ENDPOINT is set; the bucket is created if missing.
func newFiles(ctx context.Context) (*files.Store, error) {
	endpoint := os.Getenv("S3_ENDPOINT")
	if endpoint == "" {
		slog.Warn("S3_ENDPOINT not set: project files disabled")
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	fs, err := files.New(ctx, endpoint, os.Getenv("S3_ACCESS_KEY"), os.Getenv("S3_SECRET_KEY"), envOr("S3_BUCKET", "oido-files"))
	if err != nil {
		return nil, fmt.Errorf("S3_ENDPOINT: %w", err)
	}
	return fs, nil
}
