package api

import (
	"net/http"
	"strconv"
	"time"
)

// DefaultReauthMaxAge matches the lifetime of a GitHub user token.
const DefaultReauthMaxAge = 8 * time.Hour

// reauthRequired is the 403 body the storefront maps to a new login.
const reauthRequired = "reauth_required"

// freshLogin guards user-initiated repo writes (auth.md ADR-005): which
// installations a user may use is re-read from GitHub only at login, so these
// need a recent one. Older logins get 403 reauth_required.
//
// X-Login-Age (seconds) comes from auth-gateway the same way as X-User-Id; see
// requireUser. Missing or malformed counts as stale.
func (s *Server) freshLogin(next http.HandlerFunc) http.HandlerFunc {
	maxAge := s.ReauthMaxAge
	if maxAge <= 0 {
		maxAge = DefaultReauthMaxAge
	}
	return func(w http.ResponseWriter, r *http.Request) {
		age, err := strconv.ParseInt(r.Header.Get("X-Login-Age"), 10, 64)
		if err != nil || age < 0 || age > int64(maxAge/time.Second) {
			http.Error(w, reauthRequired, http.StatusForbidden)
			return
		}
		next(w, r)
	}
}
