package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestVerifyAcceptsVersionAndCaches(t *testing.T) {
	const validToken = "valid-version-token"

	var versionHits atomic.Int32
	var statusHits atomic.Int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/version":
			versionHits.Add(1)
			if r.Header.Get("Accept") != "application/json" {
				t.Errorf("expected Accept: application/json, got %q", r.Header.Get("Accept"))
			}
			if r.Header.Get("Authorization") != "Bearer "+validToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"engine":{"version":"v0.1.0-test"}}`))
		case "/api/v1/status":
			statusHits.Add(1)
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	v := NewVerifier(upstream.URL, 10*time.Second)

	if !v.Verify(context.Background(), validToken) {
		t.Fatalf("expected Verify to accept valid token via /api/v1/version")
	}
	if !v.Verify(context.Background(), validToken) {
		t.Fatalf("expected second Verify call to succeed from cache")
	}

	if got := versionHits.Load(); got != 1 {
		t.Fatalf("expected upstream /api/v1/version hit count == 1, got %d", got)
	}
	if got := statusHits.Load(); got != 0 {
		t.Fatalf("expected upstream /api/v1/status hit count == 0, got %d", got)
	}
}

func TestVerifyRejectsInvalidTokenWithoutStatusFallback(t *testing.T) {
	var versionHits atomic.Int32
	var statusHits atomic.Int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/version":
			versionHits.Add(1)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"unauthorized"}}`))
		case "/api/v1/status":
			statusHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"running"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	v := NewVerifier(upstream.URL, 10*time.Second)

	if v.Verify(context.Background(), "invalid-token") {
		t.Fatalf("expected Verify to reject invalid token")
	}
	if got := versionHits.Load(); got != 1 {
		t.Fatalf("expected /api/v1/version hit count == 1, got %d", got)
	}
	if got := statusHits.Load(); got != 0 {
		t.Fatalf("expected /api/v1/status not to be called on 401, got %d", got)
	}
}

func TestVerifyFallbackToStatusOn404(t *testing.T) {
	const validToken = "legacy-status-token"

	var versionHits atomic.Int32
	var statusHits atomic.Int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/version":
			versionHits.Add(1)
			http.NotFound(w, r)
		case "/api/v1/status":
			statusHits.Add(1)
			if r.Header.Get("Authorization") != "Bearer "+validToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"running"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	v := NewVerifier(upstream.URL, 10*time.Second)

	if !v.Verify(context.Background(), validToken) {
		t.Fatalf("expected Verify to fall back to /api/v1/status on 404 and succeed")
	}
	if !v.Verify(context.Background(), validToken) {
		t.Fatalf("expected cached token to succeed without re-probing")
	}

	if got := versionHits.Load(); got != 1 {
		t.Fatalf("expected /api/v1/version hit count == 1, got %d", got)
	}
	if got := statusHits.Load(); got != 1 {
		t.Fatalf("expected /api/v1/status hit count == 1, got %d", got)
	}
}

func TestMiddlewareMissingToken(t *testing.T) {
	v := NewVerifier("http://127.0.0.1:1", 10*time.Second)

	nextCalled := false
	h := v.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/sys/test", nil))

	if nextCalled {
		t.Fatalf("expected next handler not to be called when token is missing")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status 401, got %d", rec.Code)
	}

	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(rec.Body).Decode(&payload); err != nil {
		t.Fatalf("failed to decode error body: %v", err)
	}
	if payload.Error.Code != "unauthorized" || payload.Error.Message != "missing bearer token" {
		t.Fatalf("unexpected error payload: %+v", payload)
	}
}

func TestVerifySingleflightAndBoundedEviction(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(25 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	v := NewVerifier(upstream.URL, 10*time.Second)

	// 16 concurrent Verify calls for the same uncached token should share 1 upstream probe.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !v.Verify(context.Background(), "shared-concurrent-tok") {
				t.Errorf("expected Verify to succeed")
			}
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected singleflight to collapse 16 concurrent probes into 1, got %d", got)
	}

	// Fill cache beyond maxCacheEntries and verify it evicts only 1 entry instead of wiping all.
	for i := 0; i < maxCacheEntries+5; i++ {
		tok := fmt.Sprintf("tok-%d", i)
		v.mu.Lock()
		v.putCacheLocked([32]byte{byte(i), byte(i >> 8)}, time.Now().Add(time.Duration(i)*time.Millisecond))
		v.mu.Unlock()
		_ = tok
	}
	v.mu.RLock()
	cacheLen := len(v.cache)
	v.mu.RUnlock()
	if cacheLen != maxCacheEntries {
		t.Fatalf("expected cache size to remain bounded at %d without full wipe, got %d", maxCacheEntries, cacheLen)
	}
}
