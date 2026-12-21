// Package session keeps login sessions in Redis. The browser holds a random
// id; Redis holds sha256(id) → "user id|login unix time", so a Redis dump
// can't be replayed.
package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const TTL = 30 * 24 * time.Hour

var ErrNotFound = errors.New("session not found")

type Store struct{ rdb *redis.Client }

func New(rdb *redis.Client) *Store { return &Store{rdb: rdb} }

// Session is one login. LoginAt never changes after Create; it is zero for
// sessions written before login times were recorded, i.e. infinitely old.
type Session struct {
	UserID  string
	LoginAt time.Time
}

func (s Session) encode() string {
	return s.UserID + "|" + strconv.FormatInt(s.LoginAt.Unix(), 10)
}

func decode(v string) Session {
	uid, at, _ := strings.Cut(v, "|")
	s := Session{UserID: uid}
	if sec, err := strconv.ParseInt(at, 10, 64); err == nil {
		s.LoginAt = time.Unix(sec, 0)
	}
	return s
}

func key(sid string) string {
	h := sha256.Sum256([]byte(sid))
	return "sess:" + hex.EncodeToString(h[:])
}

// Create starts a session, logged in now, and returns its id for the cookie.
func (s *Store) Create(ctx context.Context, userID string) (string, error) {
	sid := rand.Text() + rand.Text() // 2×128 bits
	v := Session{UserID: userID, LoginAt: time.Now()}.encode()
	return sid, s.rdb.Set(ctx, key(sid), v, TTL).Err()
}

// Get returns the session. refreshed reports that the TTL was pushed back to
// the full 30 days, so the caller should re-set the cookie. Only the TTL
// moves: the login time stays what Create recorded.
func (s *Store) Get(ctx context.Context, sid string) (sess Session, refreshed bool, err error) {
	k := key(sid)
	pipe := s.rdb.Pipeline()
	get := pipe.Get(ctx, k)
	ttl := pipe.TTL(ctx, k)
	if _, err := pipe.Exec(ctx); errors.Is(err, redis.Nil) {
		return Session{}, false, ErrNotFound
	} else if err != nil {
		return Session{}, false, err
	}
	if ttl.Val() < TTL/2 {
		if err := s.rdb.Expire(ctx, k, TTL).Err(); err != nil {
			return Session{}, false, err
		}
		refreshed = true
	}
	return decode(get.Val()), refreshed, nil
}

func (s *Store) Delete(ctx context.Context, sid string) error {
	return s.rdb.Del(ctx, key(sid)).Err()
}
