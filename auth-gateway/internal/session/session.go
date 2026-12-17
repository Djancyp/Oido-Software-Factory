// Package session keeps login sessions in Redis. The browser holds a random
// id; Redis holds sha256(id) → user id, so a Redis dump can't be replayed.
package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

const TTL = 30 * 24 * time.Hour

var ErrNotFound = errors.New("session not found")

type Store struct{ rdb *redis.Client }

func New(rdb *redis.Client) *Store { return &Store{rdb: rdb} }

func key(sid string) string {
	h := sha256.Sum256([]byte(sid))
	return "sess:" + hex.EncodeToString(h[:])
}

// Create starts a session and returns its id for the cookie.
func (s *Store) Create(ctx context.Context, userID string) (string, error) {
	sid := rand.Text() + rand.Text() // 2×128 bits
	return sid, s.rdb.Set(ctx, key(sid), userID, TTL).Err()
}

// Get returns the session's user id. refreshed reports that the TTL was
// pushed back to the full 30 days, so the caller should re-set the cookie.
func (s *Store) Get(ctx context.Context, sid string) (userID string, refreshed bool, err error) {
	k := key(sid)
	pipe := s.rdb.Pipeline()
	get := pipe.Get(ctx, k)
	ttl := pipe.TTL(ctx, k)
	if _, err := pipe.Exec(ctx); errors.Is(err, redis.Nil) {
		return "", false, ErrNotFound
	} else if err != nil {
		return "", false, err
	}
	if ttl.Val() < TTL/2 {
		if err := s.rdb.Expire(ctx, k, TTL).Err(); err != nil {
			return "", false, err
		}
		refreshed = true
	}
	return get.Val(), refreshed, nil
}

func (s *Store) Delete(ctx context.Context, sid string) error {
	return s.rdb.Del(ctx, key(sid)).Err()
}
