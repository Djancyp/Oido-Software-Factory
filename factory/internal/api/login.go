package api

// Browser-approved agent login (OSF-3), a device-authorization flow in the
// style of RFC 8628:
//
//	osf ──POST /agent/login──────────► device_code (secret), user_code, link path
//	person opens /connect?code=… (signed in) ──approve(project)──►
//	osf ──POST /agent/login/poll────► 428 pending … 200 {token} once
//
// The token is minted by the poll that finds the login approved, inside the
// same tx that deletes the login, so a raw token is never stored and a
// device code yields at most one token. The two agent-port routes take no
// token (they are how one is obtained) and only ever touch the login row
// whose device code they hold.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

const (
	loginPollInterval = 5 * time.Second
	// user codes: no 0/O, 1/I, so they survive being read aloud or retyped
	userCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

func (s *Server) loginRoutes(mux *http.ServeMux) {
	mux.Handle("GET /agent-logins/{code}", requireUser(s.getLogin))
	mux.Handle("POST /agent-logins/{code}/approve", requireUser(s.approveLogin))
	mux.Handle("POST /agent-logins/{code}/deny", requireUser(s.denyLogin))
}

// newUserCode: 8 characters, 40 bits. Guessing one needs a session, and a
// code lives 10 minutes.
func newUserCode() string {
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = userCodeAlphabet[int(b[i])%len(userCodeAlphabet)] // 256 % 32 == 0: no bias
	}
	return string(b)
}

// normCode accepts what a person may type: "abcd-efgh", "ABCD EFGH".
func normCode(c string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(c))
}

// connectPath is the approval page, relative to the site: the factory doesn't
// know its public origin, the client does (it's the origin it called).
func connectPath(code string) string {
	return "/connect?code=" + url.QueryEscape(code[:4]+"-"+code[4:])
}

// ponytail: unauthenticated inserts are bounded only by Traefik's per-IP limit
// and the 10-minute expiry; add a per-IP cap here if abuse shows up.
//
// startLogin: POST /agent/login {client?} → 201 {device_code, user_code,
// verification_path, interval, expires_in}.
func (s *Server) startLogin(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Client clientInfo `json:"client"`
	}
	if r.ContentLength != 0 && !decode(w, r, &b) {
		return
	}
	if badRequest(w, b.Client.validate()) {
		return
	}
	client, _ := json.Marshal(b.Client)
	raw := make([]byte, 32)
	rand.Read(raw)
	device := "osfd_" + base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(device))
	var row store.CreateAgentLoginRow
	var err error
	for range 3 { // a user-code collision is ~1 in 10¹² per pending login; retry anyway
		row, err = s.Q.CreateAgentLogin(r.Context(), store.CreateAgentLoginParams{DeviceHash: sum[:], UserCode: newUserCode(), Client: client})
		if !isPg(err, "23505") {
			break
		}
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"device_code":       device,
		"user_code":         row.UserCode[:4] + "-" + row.UserCode[4:],
		"verification_path": connectPath(row.UserCode),
		"interval":          int(loginPollInterval.Seconds()),
		"expires_in":        int(time.Until(row.ExpiresAt.Time).Seconds()),
	})
}

// pollLogin: POST /agent/login/poll {device_code} → 428 authorization_pending,
// 429 slow_down, 403 access_denied, 410 expired_token (also: unknown or
// already used), or 200 {token, project} exactly once.
func (s *Server) pollLogin(w http.ResponseWriter, r *http.Request) {
	var b struct {
		DeviceCode string `json:"device_code"`
	}
	if !decode(w, r, &b) {
		return
	}
	if !strings.HasPrefix(b.DeviceCode, "osfd_") || len(b.DeviceCode) > 100 {
		http.Error(w, "expired_token", http.StatusGone)
		return
	}
	sum := sha256.Sum256([]byte(b.DeviceCode))
	ctx := r.Context()
	status, msg := http.StatusOK, ""
	var token string
	var proj store.ProjectBriefRow
	err := s.tx(ctx, func(q *store.Queries) error {
		l, err := q.AgentLoginForPoll(ctx, sum[:]) // FOR UPDATE: two polls can't both mint
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			status, msg = http.StatusGone, "expired_token"
			return nil
		case err != nil:
			return err
		case l.DeniedAt.Valid:
			status, msg = http.StatusForbidden, "access_denied"
			return q.DeleteAgentLogin(ctx, l.ID) // answered once; later polls see expired
		case !l.ExpiresAt.Time.After(time.Now()):
			status, msg = http.StatusGone, "expired_token"
			return nil
		case !l.ApprovedBy.Valid:
			status, msg = http.StatusPreconditionRequired, "authorization_pending"
			if l.PolledAt.Valid && time.Since(l.PolledAt.Time) < loginPollInterval-time.Second { // 1 s of jitter allowed
				status, msg = http.StatusTooManyRequests, "slow_down"
			}
			return q.TouchAgentLogin(ctx, l.ID)
		}
		// approved: mint now, as the approver, and use the login up
		_, token, err = mintToken(ctx, q, l.ProjectID, l.ApprovedBy, l.TokenName.String, "browser", l.TasksWrite)
		if errors.Is(err, pgx.ErrNoRows) { // no longer a member of that project
			status, msg = http.StatusForbidden, "access_denied"
			return q.DeleteAgentLogin(ctx, l.ID)
		} else if err != nil {
			return err
		}
		if proj, err = q.ProjectBrief(ctx, l.ProjectID); err != nil {
			return err
		}
		return q.DeleteAgentLogin(ctx, l.ID)
	})
	switch {
	case err != nil:
		s.fail(w, r, err)
	case status != http.StatusOK:
		http.Error(w, msg, status)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"token": token, "project": proj})
	}
}

// getLogin: GET /agent-logins/{code} → what the person is approving: the
// machine as it reported itself, when, until when, and suggested_project_id:
// the approver's one project that has the repo osf login ran in (ADR-Q07),
// null when none or several do. 404 unknown/expired/decided.
func (s *Server) getLogin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	l, err := s.Q.PendingAgentLogin(ctx, normCode(r.PathValue("code")))
	if s.boardErr(w, r, err, "") {
		return
	}
	var suggested *pgtype.UUID
	var c clientInfo
	if json.Unmarshal(l.Client, &c) == nil && c.Repo != "" {
		ids, err := s.Q.MemberProjectsWithRepo(ctx, store.MemberProjectsWithRepoParams{UserID: userID(ctx), FullName: c.Repo})
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if len(ids) == 1 {
			suggested = &ids[0]
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"client": l.Client, "created_at": l.CreatedAt, "expires_at": l.ExpiresAt, "suggested_project_id": suggested})
}

// approveLogin: {project_id, name, tasks_write?}. The token is minted on the
// next poll, as this user, for that project, with tasks_write (default false).
// 404 if the code is gone or the project isn't theirs.
func (s *Server) approveLogin(w http.ResponseWriter, r *http.Request) {
	var b struct {
		ProjectID  pgtype.UUID `json:"project_id"`
		Name       string      `json:"name"`
		TasksWrite bool        `json:"tasks_write"`
	}
	if !decode(w, r, &b) {
		return
	}
	name := strings.TrimSpace(b.Name)
	if badRequest(w, map[bool]string{true: "name must be 1-50 characters"}[!runeLen(name, 1, 50)]) {
		return
	}
	code := normCode(r.PathValue("code"))
	n, err := s.recordedRows(r, b.ProjectID, noTask, "token.approve_login", map[string]any{"name": name, "tasks_write": b.TasksWrite}, func(q *store.Queries) (int64, error) {
		return q.ApproveAgentLogin(r.Context(), store.ApproveAgentLoginParams{UserID: userID(r.Context()), ProjectID: b.ProjectID, TokenName: pgtype.Text{String: name, Valid: true}, TasksWrite: b.TasksWrite, UserCode: code})
	})
	s.writeRows(w, r, n, err)
}

// denyLogin: the person didn't start this login. No project yet, so nothing
// to audit against (audit rows are per project).
func (s *Server) denyLogin(w http.ResponseWriter, r *http.Request) {
	n, err := s.Q.DenyAgentLogin(r.Context(), normCode(r.PathValue("code")))
	s.writeRows(w, r, n, err)
}
