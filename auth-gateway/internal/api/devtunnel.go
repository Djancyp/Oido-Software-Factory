package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// FollowTunnel (dev only) keeps the GitHub App's webhook URL pointed at the
// cloudflared quick tunnel, whose hostname changes on every tunnel restart.
// It reads the hostname from cloudflared's metrics server (GET /quicktunnel)
// and, when it differs from the App's webhook URL, patches the App's hook
// config with the App JWT. Runs until ctx ends.
func (s *Server) FollowTunnel(ctx context.Context, metricsURL string, every time.Duration) {
	applied := ""
	for {
		url, err := s.syncTunnelURL(ctx, metricsURL, applied)
		if err != nil {
			slog.Warn("dev tunnel: webhook URL not synced", "err", err)
		}
		applied = url
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// syncTunnelURL returns the webhook URL now set on the App. GitHub is only
// called when the tunnel's URL differs from applied (the last URL set).
func (s *Server) syncTunnelURL(ctx context.Context, metricsURL, applied string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metricsURL+"/quicktunnel", nil)
	if err != nil {
		return applied, err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return applied, err // tunnel not up yet
	}
	defer res.Body.Close()
	var qt struct {
		Hostname string `json:"hostname"`
	}
	if err := json.NewDecoder(res.Body).Decode(&qt); err != nil || qt.Hostname == "" {
		return applied, fmt.Errorf("no quick tunnel hostname yet")
	}
	want := "https://" + qt.Hostname + "/api/github/webhook"
	if want == applied {
		return applied, nil
	}
	jwt, err := s.App.jwt(time.Now())
	if err != nil {
		return applied, err
	}
	var cfg struct {
		URL string `json:"url"`
	}
	if err := s.githubGet(ctx, jwt, "/app/hook/config", &cfg); err != nil {
		return applied, err
	}
	if cfg.URL != want {
		if err := s.githubDo(ctx, http.MethodPatch, jwt, "/app/hook/config", map[string]string{"url": want}, &cfg); err != nil {
			return applied, err
		}
		slog.Info("dev tunnel: GitHub App webhook URL updated", "url", want)
	}
	return want, nil
}
