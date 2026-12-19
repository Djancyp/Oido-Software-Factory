package triage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// Client calls TypeSafe's HTTP API (no Go SDK). Retries are the caller's:
// the worker backs off per job (Retry-After on 429/529).
type Client struct {
	BaseURL string // https://api.typesafe.ai
	HTTP    *http.Client
}

// APIError is a non-2xx answer; never read as an answer.
type APIError struct {
	Status     int
	Message    string
	RetryAfter time.Duration
}

func (e *APIError) Error() string { return fmt.Sprintf("typesafe: %d %s", e.Status, e.Message) }

// Retryable: rate limited, overloaded or a server error. 400/401/422 are not.
func (e *APIError) Retryable() bool {
	return e.Status == 429 || e.Status == 529 || e.Status >= 500
}

// Ask sends the request; raw is the exact response body, kept for audit.
func (c *Client) Ask(ctx context.Context, key string, req Request) (res Response, raw []byte, err error) {
	body, err := json.Marshal(req)
	if err != nil {
		return res, nil, err
	}
	raw, err = c.do(ctx, key, http.MethodPost, "/v1/systemone", body)
	if err != nil {
		return res, nil, err
	}
	return res, raw, json.Unmarshal(raw, &res)
}

// CheckKey: nil if the key is accepted (GET /v1/models).
func (c *Client) CheckKey(ctx context.Context, key string) error {
	_, err := c.do(ctx, key, http.MethodGet, "/v1/models", nil)
	return err
}

func (c *Client) do(ctx context.Context, key, method, path string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("typesafe: %w", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("typesafe: %w", err)
	}
	if res.StatusCode/100 != 2 {
		e := &APIError{Status: res.StatusCode, Message: string(bytes.TrimSpace(b[:min(len(b), 500)]))}
		if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil {
			e.RetryAfter = time.Duration(s) * time.Second
		}
		return nil, e
	}
	return b, nil
}
