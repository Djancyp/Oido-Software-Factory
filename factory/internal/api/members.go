package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/notify"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Project members (docs/architecture/pipeline.md). Members share the board,
// triage actions and the agent queue; settings stay with the owner.
func (s *Server) memberRoutes(mux *http.ServeMux) {
	mux.Handle("GET /projects/{id}/members", requireUser(s.listMembers))
	mux.Handle("POST /projects/{id}/members", requireUser(s.addMember))
	mux.Handle("DELETE /projects/{id}/members/{uid}", requireUser(s.removeMember))
}

func (s *Server) listMembers(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	ms, err := s.Q.ListMembers(r.Context(), store.ListMembersParams{ProjectID: pid, UserID: userID(r.Context())})
	if s.boardErr(w, r, err, "") {
		return
	}
	if len(ms) == 0 { // not a member: the project doesn't exist for you
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, ms)
}

// addMember: {"login"} (GitHub username of someone who has signed in once).
// 404 = not your project; 422 = no such user here yet.
func (s *Server) addMember(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b struct {
		Login string `json:"login"`
	}
	if !decode(w, r, &b) {
		return
	}
	login := strings.TrimPrefix(strings.TrimSpace(b.Login), "@")
	if badRequest(w, map[bool]string{true: "login must be 1-39 characters"}[!runeLen(login, 1, 39)]) {
		return
	}
	ctx, uid := r.Context(), userID(r.Context())
	if _, err := s.Q.OwnedProject(ctx, store.OwnedProjectParams{ID: pid, OwnerID: uid}); s.boardErr(w, r, err, "") {
		return
	}
	var id pgtype.UUID
	err := s.tx(ctx, func(q *store.Queries) (err error) {
		if id, err = q.AddMember(ctx, store.AddMemberParams{Login: login, ProjectID: pid, OwnerID: uid}); err != nil {
			return err
		}
		detail := map[string]any{"user_id": id, "login": login}
		if err = record(r, q, pid, noTask, "member.add", detail); err != nil {
			return err
		}
		return notify.Fanout(ctx, q, pid, noTask, "member.add", detail, audit.User(uid))
	})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "no user with that GitHub login has signed in yet", http.StatusUnprocessableEntity)
		return
	}
	if s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// removeMember: the owner removes a member, or a member leaves. Their agent
// tokens are revoked and their claims expire, so the reaper hands tasks back.
func (s *Server) removeMember(w http.ResponseWriter, r *http.Request) {
	pid, mid, ok := pathIDs(w, r, "uid")
	if !ok {
		return
	}
	var n int64
	err := s.tx(r.Context(), func(q *store.Queries) (err error) {
		ctx := r.Context()
		if n, err = q.RemoveMember(ctx, store.RemoveMemberParams{ProjectID: pid, MemberID: mid, UserID: userID(ctx)}); err != nil || n == 0 {
			return err
		}
		toks, err := q.RevokeMemberTokens(ctx, store.RevokeMemberTokensParams{ProjectID: pid, UserID: mid})
		for _, t := range toks {
			if err == nil {
				err = q.ExpireTokenClaims(ctx, t)
			}
		}
		if err != nil {
			return err
		}
		return record(r, q, pid, noTask, "member.remove", map[string]any{"user_id": mid, "tokens_revoked": len(toks)})
	})
	s.writeRows(w, r, n, err)
}
