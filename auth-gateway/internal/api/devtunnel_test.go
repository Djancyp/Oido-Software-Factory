package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestSyncTunnelURL(t *testing.T) {
	host := "a-b-c.trycloudflare.com"
	cf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"hostname": host})
	}))
	defer cf.Close()

	var mu sync.Mutex
	hookURL, patches := "https://old.trycloudflare.com/api/github/webhook", 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/app/hook/config" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPatch {
			var in struct{ URL string }
			json.NewDecoder(r.Body).Decode(&in)
			hookURL = in.URL
			patches++
		}
		json.NewEncoder(w).Encode(map[string]string{"url": hookURL})
	}))
	defer gh.Close()

	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	s := &Server{GitHubAPI: gh.URL, HTTP: gh.Client(), App: &GitHubApp{ID: "1", Key: key}}
	ctx := context.Background()
	want := "https://" + host + "/api/github/webhook"

	got, err := s.syncTunnelURL(ctx, cf.URL, "")
	if err != nil || got != want || hookURL != want || patches != 1 {
		t.Fatalf("first sync: got=%q err=%v hook=%q patches=%d", got, err, hookURL, patches)
	}
	if got, _ := s.syncTunnelURL(ctx, cf.URL, got); got != want || patches != 1 {
		t.Fatalf("unchanged tunnel must not patch: patches=%d", patches)
	}
	host = "d-e-f.trycloudflare.com" // tunnel restarted
	if got, _ := s.syncTunnelURL(ctx, cf.URL, got); got != "https://"+host+"/api/github/webhook" || patches != 2 {
		t.Fatalf("new tunnel: got=%q patches=%d", got, patches)
	}
	if got, err := s.syncTunnelURL(ctx, "http://127.0.0.1:1", "kept"); err == nil || got != "kept" {
		t.Fatalf("tunnel down: got=%q err=%v", got, err)
	}
}
