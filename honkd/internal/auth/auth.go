package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	defaultCacheTTL = 10 * time.Second
	defaultTimeout  = 5 * time.Second
	maxCacheEntries = 256
)

type cacheEntry struct {
	expiresAt time.Time
}

// Verifier validates bearer tokens against the upstream honk-core /api/v1/version
// endpoint (with a /api/v1/status fallback on 404) using a short in-memory TTL cache.
type Verifier struct {
	upstream string
	ttl      time.Duration
	client   *http.Client

	mu    sync.RWMutex
	cache map[[32]byte]cacheEntry
}

// NewVerifier creates a token verifier for the given upstream base URL.
// If ttl <= 0, a default 10s cache TTL is used.
func NewVerifier(upstream string, ttl time.Duration) *Verifier {
	if ttl <= 0 {
		ttl = defaultCacheTTL
	}
	return &Verifier{
		upstream: strings.TrimRight(strings.TrimSpace(upstream), "/"),
		ttl:      ttl,
		client:   &http.Client{Timeout: defaultTimeout},
		cache:    make(map[[32]byte]cacheEntry),
	}
}

// Middleware wraps next so only requests carrying a valid bearer token (via
// Authorization: Bearer <token> header or ?token=<token> query parameter) are
// allowed through. Invalid or unverified requests receive HTTP 401 JSON.
func (v *Verifier) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := ExtractToken(r)
		if token == "" {
			writeUnauthorized(w, "missing bearer token")
			return
		}

		if !v.Verify(r.Context(), token) {
			writeUnauthorized(w, "invalid or expired token")
			return
		}

		next.ServeHTTP(w, r)
	})
}

// Verify returns true if token is currently cached or accepted by upstream
// GET <upstream>/api/v1/version with HTTP 200 (falling back to
// GET <upstream>/api/v1/status if /api/v1/version returns HTTP 404).
func (v *Verifier) Verify(ctx context.Context, token string) bool {
	if token == "" {
		return false
	}

	key := sha256.Sum256([]byte(token))
	now := time.Now()

	v.mu.RLock()
	entry, ok := v.cache[key]
	v.mu.RUnlock()
	if ok && now.Before(entry.expiresAt) {
		return true
	}

	status, err := v.probeToken(ctx, "/api/v1/version", token)
	if err != nil {
		return false
	}
	if status == http.StatusNotFound {
		status, err = v.probeToken(ctx, "/api/v1/status", token)
		if err != nil {
			return false
		}
	}
	if status != http.StatusOK {
		return false
	}

	v.mu.Lock()
	if len(v.cache) >= maxCacheEntries {
		for k, e := range v.cache {
			if !now.Before(e.expiresAt) {
				delete(v.cache, k)
			}
		}
		// If still at capacity, reset map to stay bounded.
		if len(v.cache) >= maxCacheEntries {
			v.cache = make(map[[32]byte]cacheEntry)
		}
	}
	v.cache[key] = cacheEntry{expiresAt: now.Add(v.ttl)}
	v.mu.Unlock()

	return true
}

func (v *Verifier) probeToken(ctx context.Context, path, token string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.upstream+path, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := v.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	return resp.StatusCode, nil
}

// ExtractToken retrieves a bearer token from the Authorization header or the
// "token" query parameter.
func ExtractToken(r *http.Request) string {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
		if tok := strings.TrimSpace(authz[7:]); tok != "" {
			return tok
		}
	}
	if tok := strings.TrimSpace(r.URL.Query().Get("token")); tok != "" {
		return tok
	}
	return ""
}

func writeUnauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("WWW-Authenticate", `Bearer realm="honkd"`)
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":    "unauthorized",
			"message": msg,
		},
	})
}
