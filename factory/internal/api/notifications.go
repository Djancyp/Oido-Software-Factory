package api

import (
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

const notificationsPage = 100

func (s *Server) notificationRoutes(mux *http.ServeMux) {
	mux.Handle("GET /notifications", requireUser(s.listNotifications))
	mux.Handle("GET /notifications/unread-count", requireUser(s.countUnreadNotifications))
	mux.Handle("GET /notifications/unread", requireUser(s.countUnreadNotifications))
	mux.Handle("POST /notifications/{id}/read", requireUser(s.markNotificationRead))
	mux.Handle("PUT /notifications/{id}/read", requireUser(s.markNotificationRead))
	mux.Handle("POST /notifications/read", requireUser(s.markNotificationsRead))
	mux.Handle("POST /notifications/read-all", requireUser(s.markNotificationsRead))
}

func (s *Server) listNotifications(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := notificationScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if pid.Valid {
		if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)}); s.boardErr(w, r, err, "") {
			return
		}
	}
	if tid.Valid {
		if _, err := s.Q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid}); s.boardErr(w, r, err, "") {
			return
		}
	}

	q := r.URL.Query()
	lim := notificationsPage
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > notificationsPage {
			http.Error(w, "limit must be between 1 and 100", http.StatusBadRequest)
			return
		}
		lim = n
	}
	var before pgtype.Int8
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			http.Error(w, "before must be a notification id", http.StatusBadRequest)
			return
		}
		before = pgtype.Int8{Int64: n, Valid: true}
	}
	unreadOnly := q.Get("unread") == "1" || q.Get("unread") == "true"

	rows, err := s.Q.ListNotifications(ctx, store.ListNotificationsParams{
		RecipientID: userID(ctx),
		ProjectID:   pid,
		TaskID:      tid,
		UnreadOnly:  unreadOnly,
		BeforeID:    before,
		Lim:         int32(lim),
	})
	if s.writeErr(w, r, err) {
		return
	}
	if rows == nil {
		rows = []store.Notification{}
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) countUnreadNotifications(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := notificationScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if pid.Valid {
		if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)}); s.boardErr(w, r, err, "") {
			return
		}
	}
	if tid.Valid {
		if _, err := s.Q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid}); s.boardErr(w, r, err, "") {
			return
		}
	}
	count, err := s.Q.CountUnreadNotifications(ctx, store.CountUnreadNotificationsParams{
		RecipientID: userID(ctx),
		ProjectID:   pid,
		TaskID:      tid,
	})
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": count, "unread": count})
}

func (s *Server) markNotificationRead(w http.ResponseWriter, r *http.Request) {
	nid, ok := pathInt64(w, r, "id")
	if !ok {
		return
	}
	pid, tid, ok := notificationScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if pid.Valid {
		if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)}); s.boardErr(w, r, err, "") {
			return
		}
	}
	if tid.Valid {
		if _, err := s.Q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid}); s.boardErr(w, r, err, "") {
			return
		}
	}
	_, err := s.Q.MarkNotificationRead(ctx, store.MarkNotificationReadParams{
		ID:          nid,
		RecipientID: userID(ctx),
		ProjectID:   pid,
		TaskID:      tid,
	})
	if err == pgx.ErrNoRows {
		http.NotFound(w, r)
		return
	}
	if s.writeErr(w, r, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) markNotificationsRead(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := notificationScope(w, r)
	if !ok {
		return
	}
	if r.Body != nil && r.ContentLength != 0 {
		var body struct {
			ProjectID string `json:"project_id"`
			TaskID    string `json:"task_id"`
		}
		if !decode(w, r, &body) {
			return
		}
		if body.ProjectID != "" {
			if pid.Scan(body.ProjectID) != nil {
				http.Error(w, "project_id must be a uuid", http.StatusBadRequest)
				return
			}
		}
		if body.TaskID != "" {
			if tid.Scan(body.TaskID) != nil {
				http.Error(w, "task_id must be a uuid", http.StatusBadRequest)
				return
			}
			if !pid.Valid {
				http.Error(w, "task_id requires project_id", http.StatusBadRequest)
				return
			}
		}
	}
	ctx := r.Context()
	if pid.Valid {
		if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)}); s.boardErr(w, r, err, "") {
			return
		}
	}
	if tid.Valid {
		if _, err := s.Q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid}); s.boardErr(w, r, err, "") {
			return
		}
	}
	_, err := s.Q.MarkNotificationsRead(ctx, store.MarkNotificationsReadParams{
		RecipientID: userID(ctx),
		ProjectID:   pid,
		TaskID:      tid,
	})
	if s.writeErr(w, r, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func notificationScope(w http.ResponseWriter, r *http.Request) (pgtype.UUID, pgtype.UUID, bool) {
	var pid, tid pgtype.UUID
	q := r.URL.Query()
	if v := q.Get("project_id"); v != "" {
		if pid.Scan(v) != nil {
			http.Error(w, "project_id must be a uuid", http.StatusBadRequest)
			return pid, tid, false
		}
	}
	if v := q.Get("project"); v != "" && !pid.Valid {
		if pid.Scan(v) != nil {
			http.Error(w, "project must be a uuid", http.StatusBadRequest)
			return pid, tid, false
		}
	}
	if v := q.Get("task_id"); v != "" {
		if tid.Scan(v) != nil {
			http.Error(w, "task_id must be a uuid", http.StatusBadRequest)
			return pid, tid, false
		}
		if !pid.Valid {
			http.Error(w, "task_id requires project_id", http.StatusBadRequest)
			return pid, tid, false
		}
	}
	return pid, tid, true
}

func pathInt64(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	n, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || n <= 0 {
		http.NotFound(w, r)
		return 0, false
	}
	return n, true
}
