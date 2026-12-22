package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Live updates: triggers NOTIFY `board` (migration 000011, any board row)
// and `activity` (000021, a new audit row) with the project id; Listen holds
// one LISTEN connection and wakes that project's open event streams, which
// send `change` (re-read the board) or `activity` (fetch the feed after the
// last id seen). Subscriptions are keyed "<channel>:<project id>".
// ponytail: in-process fan-out, one LISTEN per factory replica; fine for
// many replicas too, since each one listens itself.

// streamPing is the board stream's keep-alive and membership re-check
// interval (a var so tests can shorten it).
var streamPing = 25 * time.Second

type hub struct {
	mu   sync.Mutex
	subs map[string]map[chan struct{}]struct{} // project id → streams
}

func (h *hub) subscribe(pid string) (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	if h.subs == nil {
		h.subs = map[string]map[chan struct{}]struct{}{}
	}
	if h.subs[pid] == nil {
		h.subs[pid] = map[chan struct{}]struct{}{}
	}
	h.subs[pid][ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs[pid], ch)
		if len(h.subs[pid]) == 0 {
			delete(h.subs, pid)
		}
		h.mu.Unlock()
	}
}

func (h *hub) publish(pid string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[pid] {
		select {
		case ch <- struct{}{}:
		default: // a wake-up is already pending; one re-read covers both
		}
	}
}

// Listen keeps a LISTEN board connection open until ctx ends, reconnecting
// after errors. Changes made while reconnecting are missed; the browser also
// re-reads when its stream reconnects or its tab regains focus.
func (s *Server) Listen(ctx context.Context, pool *pgxpool.Pool) {
	for ctx.Err() == nil {
		if err := s.listenOnce(ctx, pool); err != nil && ctx.Err() == nil {
			slog.Warn("board listen", "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}
}

func (s *Server) listenOnce(ctx context.Context, pool *pgxpool.Pool) error {
	pc, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	conn := pc.Hijack() // ours alone: a LISTENing conn must never go back to the pool
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "LISTEN board; LISTEN activity"); err != nil {
		return err
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		s.live.publish(n.Channel + ":" + n.Payload)
	}
}

// boardEvents streams `change` (re-read the board) and `activity` (fetch
// /activity?after=<last id>) events for one project (text/event-stream).
// They carry no data, so nothing leaks past the membership check made here;
// membership is re-checked on every ping, so a removed member's stream ends
// within one ping interval.
func (s *Server) boardEvents(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	if _, err := s.Q.GetProject(r.Context(), store.GetProjectParams{ID: id, UserID: userID(r.Context())}); s.boardErr(w, r, err, "") {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	board, unsubBoard := s.live.subscribe("board:" + id.String())
	defer unsubBoard()
	activity, unsubActivity := s.live.subscribe("activity:" + id.String())
	defer unsubActivity()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	fmt.Fprint(w, "retry: 3000\n\n")
	flusher.Flush()
	ping := time.NewTicker(streamPing) // keeps proxies from closing an idle stream
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-board:
			fmt.Fprint(w, "event: change\ndata: {}\n\n")
		case <-activity:
			fmt.Fprint(w, "event: activity\ndata: {}\n\n")
		case <-ping.C:
			// membership can be revoked mid-stream: end it then (any error,
			// e.g. a DB blip, also ends it; the browser just reconnects)
			if _, err := s.Q.GetProject(r.Context(), store.GetProjectParams{ID: id, UserID: userID(r.Context())}); err != nil {
				return
			}
			fmt.Fprint(w, ": ping\n\n")
		}
		flusher.Flush()
	}
}
