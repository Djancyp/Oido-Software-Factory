package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/endpoints"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/api"
	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/events"
	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/session"
	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("auth-gateway stopped", "err", err)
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

	ropt, err := redis.ParseURL(os.Getenv("REDIS_URL"))
	if err != nil {
		return fmt.Errorf("REDIS_URL: %w", err)
	}
	rdb := redis.NewClient(ropt)
	defer rdb.Close()
	if err := rdb.Ping(ctx).Err(); err != nil {
		return err
	}

	publicURL := strings.TrimSuffix(os.Getenv("PUBLIC_URL"), "/")
	clientID, clientSecret := os.Getenv("GITHUB_CLIENT_ID"), os.Getenv("GITHUB_CLIENT_SECRET")
	if publicURL == "" || clientID == "" || clientSecret == "" {
		return errors.New("PUBLIC_URL, GITHUB_CLIENT_ID and GITHUB_CLIENT_SECRET must be set (see docs/architecture/auth.md)")
	}
	gw := &api.Server{
		DB:       pool,
		Q:        store.New(pool),
		Sessions: session.New(rdb),
		OAuth: &oauth2.Config{
			ClientID:     clientID,
			ClientSecret: clientSecret,
			Endpoint:     endpoints.GitHub,
			RedirectURL:  publicURL + "/api/auth/github/callback",
		},
		GitHubAPI: "https://api.github.com",
		HTTP:      &http.Client{Timeout: 10 * time.Second},
	}
	if gw.App, err = loadGitHubApp(); err != nil {
		return err
	}
	// Issue sync (docs/architecture/github-issues.md): webhook events go to
	// RabbitMQ, and factory mints installation tokens on the internal port.
	if url := os.Getenv("AMQP_URL"); url != "" && gw.App != nil {
		gw.Events = &events.Publisher{URL: url}
		defer gw.Events.Close()
	}
	// Dev only: keep the App's webhook URL on the cloudflared quick tunnel
	// (docker-compose.dev.yml `tunnel`), whose hostname changes per restart.
	if m := os.Getenv("DEV_TUNNEL_METRICS_URL"); m != "" && gw.App != nil {
		go gw.FollowTunnel(ctx, m, 30*time.Second)
	}
	var internalSrv *http.Server
	if gw.App != nil {
		secret, err := loadInternalSecret()
		if err != nil {
			return err
		}
		if secret != nil {
			internalSrv = &http.Server{
				Addr:              ":" + envOr("INTERNAL_PORT", "8081"), // no Traefik router: Docker network only
				Handler:           gw.InternalRoutes(secret),
				ReadHeaderTimeout: 5 * time.Second,
			}
		}
	}

	mux := http.NewServeMux()
	mux.Handle("/", gw.Routes())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			http.Error(w, "db down", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})

	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	errCh := make(chan error, 2)
	go func() {
		slog.Info("auth-gateway listening", "addr", addr)
		errCh <- srv.ListenAndServe()
	}()
	if internalSrv != nil {
		go func() {
			slog.Info("auth-gateway internal API listening", "addr", internalSrv.Addr)
			errCh <- internalSrv.ListenAndServe()
		}()
	}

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
	if internalSrv != nil {
		internalSrv.Shutdown(shutdownCtx)
	}
	return srv.Shutdown(shutdownCtx)
}

// loadInternalSecret reads the shared secret for the internal API. Unset →
// internal API off (factory can't sync issues); set but weak → startup error.
func loadInternalSecret() ([]byte, error) {
	file := os.Getenv("INTERNAL_TOKEN_FILE")
	if file == "" {
		slog.Warn("INTERNAL_TOKEN_FILE not set: internal API (installation tokens for factory) disabled")
		return nil, nil
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("INTERNAL_TOKEN_FILE: %w", err)
	}
	secret := bytes.TrimSpace(b)
	if len(secret) < 32 {
		return nil, errors.New("INTERNAL_TOKEN_FILE: secret must be at least 32 characters (openssl rand -hex 32)")
	}
	return secret, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// loadGitHubApp enables repo access. Unset GITHUB_APP_ID keeps login-only
// mode; set but incomplete is a startup error.
func loadGitHubApp() (*api.GitHubApp, error) {
	id := os.Getenv("GITHUB_APP_ID")
	if id == "" {
		slog.Warn("GITHUB_APP_ID not set: GitHub installs and repo access disabled")
		return nil, nil
	}
	slug, secret, keyFile := os.Getenv("GITHUB_APP_SLUG"), os.Getenv("GITHUB_WEBHOOK_SECRET"), os.Getenv("GITHUB_APP_PRIVATE_KEY_FILE")
	if slug == "" || secret == "" || keyFile == "" {
		return nil, errors.New("GITHUB_APP_ID set: GITHUB_APP_SLUG, GITHUB_WEBHOOK_SECRET and GITHUB_APP_PRIVATE_KEY_FILE must be set too")
	}
	pemBytes, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("GITHUB_APP_PRIVATE_KEY_FILE: %w", err)
	}
	key, err := api.ParseAppKey(pemBytes)
	if err != nil {
		return nil, fmt.Errorf("GITHUB_APP_PRIVATE_KEY_FILE: %w", err)
	}
	return &api.GitHubApp{ID: id, Slug: slug, Key: key, WebhookSecret: []byte(secret)}, nil
}
