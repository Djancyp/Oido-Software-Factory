package api

import (
	"bytes"
	"log/slog"
	"sync"
	"testing"
)

// logToTest sends slog output to t.Log for the rest of the test, so the
// error behind a 500 ("request failed" from s.fail) shows up in the failing
// test's output instead of only in the interleaved stderr of the run.
func logToTest(t *testing.T) {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&testWriter{t: t}, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

type testWriter struct {
	mu sync.Mutex
	t  *testing.T
}

func (w *testWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.t.Log(string(bytes.TrimRight(p, "\n")))
	return len(p), nil
}
