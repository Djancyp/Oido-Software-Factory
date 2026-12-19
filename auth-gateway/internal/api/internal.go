package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// ---- webhook → RabbitMQ (ADR-I01)

// publishEvent forwards a verified webhook body. No publisher configured →
// dropped (issue sync off); with one, nil only once a queue holds it.
func (s *Server) publishEvent(r *http.Request, event, action string, installationID int64, body []byte) error {
	if s.Events == nil {
		return nil
	}
	delivery := r.Header.Get("X-GitHub-Delivery")
	if delivery == "" || action == "" || installationID == 0 {
		return errors.New("missing delivery id, action or installation")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	return s.Events.Publish(ctx, event+"."+action, amqp.Publishing{
		ContentType: "application/json",
		MessageId:   delivery, // consumers dedupe / trace by it
		Type:        event,
		Timestamp:   time.Now(),
		Headers:     amqp.Table{"installation_id": installationID},
		Body:        body,
	})
}

// ---- internal API (ADR-I02): its own listener, no Traefik router.

// InternalRoutes serves service-to-service calls, authenticated by a shared
// bearer secret. Mount it only on the internal port.
func (s *Server) InternalRoutes(secret []byte) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/installations/{id}/token", s.internalToken)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), secret) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// internalToken mints an installation token, optionally narrowed by
// {"repository_ids": [...], "permissions": {"issues": "write"}}.
// Suspended or unknown installation → 404. Never logs the token.
func (s *Server) internalToken(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	var scope *tokenScope
	if r.ContentLength != 0 {
		scope = new(tokenScope)
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(scope); err != nil {
			http.Error(w, "invalid JSON body", http.StatusBadRequest)
			return
		}
	}
	active, err := s.Q.InstallationActive(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !active {
		http.NotFound(w, r)
		return
	}
	t, err := s.mintToken(r.Context(), id, scope)
	if err != nil {
		// e.g. repo not in the installation, or a permission the App lacks
		slog.Warn("installation token refused", "installation", id, "err", err)
		http.Error(w, "github refused the token", http.StatusBadGateway)
		return
	}
	writeJSON(w, t)
}
