package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/redistest"
	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/session"
)

func TestVerifyLoginAge(t *testing.T) {
	const uid = "7f1c9f0e-6a43-4c0e-9d53-1f2f7c1b2a3d"
	rdb, fake := redistest.New()
	s := &Server{Sessions: session.New(rdb)}
	h := s.Routes()
	verify := func(sid string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/auth/verify", nil)
		req.Header.Set("X-Login-Age", "1") // a client's own value is never echoed
		if sid != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sid})
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	sid, err := s.Sessions.Create(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	var k string
	for k = range fake.Values {
	}
	ago := func(d time.Duration) string { return uid + "|" + strconv.FormatInt(time.Now().Add(-d).Unix(), 10) }

	for _, c := range []struct {
		name, value string
		min, max    int64 // seconds
	}{
		{"just logged in", fake.Values[k], 0, 60},
		{"logged in 9h ago", ago(9 * time.Hour), 9 * 3600, 9*3600 + 60},
		{"clock went back", ago(-time.Hour), 0, 0},
		{"legacy session: always stale", uid, int64((session.TTL * 12).Seconds()), 1 << 62},
	} {
		fake.Values[k] = c.value
		rec := verify(sid)
		if rec.Code != http.StatusNoContent || rec.Header().Get("X-User-Id") != uid {
			t.Fatalf("%s: %d %v", c.name, rec.Code, rec.Header())
		}
		age, err := strconv.ParseInt(rec.Header().Get("X-Login-Age"), 10, 64)
		if err != nil || age < c.min || age > c.max {
			t.Errorf("%s: X-Login-Age %q, want %d..%d", c.name, rec.Header().Get("X-Login-Age"), c.min, c.max)
		}
	}
	for _, sid := range []string{"", "unknown"} {
		if rec := verify(sid); rec.Code != http.StatusUnauthorized || rec.Header().Get("X-Login-Age") != "" {
			t.Errorf("sid %q: %d %v, want 401 without a login age", sid, rec.Code, rec.Header())
		}
	}
}
