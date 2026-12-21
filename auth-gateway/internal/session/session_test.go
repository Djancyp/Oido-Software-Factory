package session

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/redistest"
)

const uid = "7f1c9f0e-6a43-4c0e-9d53-1f2f7c1b2a3d"

func TestCreateRecordsLoginTime(t *testing.T) {
	rdb, _ := redistest.New()
	s, ctx := New(rdb), context.Background()
	sid, err := s.Create(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	got, refreshed, err := s.Get(ctx, sid)
	if err != nil || refreshed || got.UserID != uid {
		t.Fatalf("Get: %+v refreshed=%v err=%v", got, refreshed, err)
	}
	if age := time.Since(got.LoginAt); age < 0 || age > time.Minute {
		t.Fatalf("login age %v, want about 0", age)
	}
	if err := s.Delete(ctx, sid); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(ctx, sid); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after Delete: %v", err)
	}
}

// Using a session keeps it alive but must never make its login look fresher.
func TestRefreshKeepsLoginTime(t *testing.T) {
	rdb, fake := redistest.New()
	s, ctx := New(rdb), context.Background()
	login := time.Now().Add(-20 * 24 * time.Hour).Truncate(time.Second)
	k := key("sid")
	fake.Values[k] = Session{UserID: uid, LoginAt: login}.encode()
	fake.TTLs[k] = TTL / 3

	for _, wantRefresh := range []bool{true, false} {
		got, refreshed, err := s.Get(ctx, "sid")
		if err != nil || refreshed != wantRefresh {
			t.Fatalf("refreshed=%v err=%v, want refreshed=%v", refreshed, err, wantRefresh)
		}
		if got.UserID != uid || !got.LoginAt.Equal(login) {
			t.Fatalf("got %+v, want login at %v", got, login)
		}
		if fake.TTLs[k] != TTL {
			t.Fatalf("TTL %v, want %v", fake.TTLs[k], TTL)
		}
	}
}

// Sessions from before login times were stored hold only the user id: still
// signed in, but with no login time.
func TestLegacySession(t *testing.T) {
	rdb, fake := redistest.New()
	for _, v := range []string{uid, uid + "|", uid + "|junk"} {
		fake.Values[key("old")] = v
		fake.TTLs[key("old")] = TTL
		got, _, err := New(rdb).Get(context.Background(), "old")
		if err != nil || got.UserID != uid || !got.LoginAt.IsZero() {
			t.Errorf("%q: %+v err=%v, want the user id and a zero login time", v, got, err)
		}
	}
}
