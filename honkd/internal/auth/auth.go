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

type verifyCall struct {
	wg    sync.WaitGroup
	valid bool
}

// Verifier validates bearer tokens against the upstream honk-core /api/v1/version
// endpoint (with a /api/v1/status fallback on 404) using a short in-memory TTL cache.
type Verifier struct {
	upstream string
	ttl      time.Duration
	client   *http.Client

	mu       sync.RWMutex
	cache    map[[32]byte]cacheEntry
	inFlight map[[32]byte]*verifyCall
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
		inFlight: make(map[[32]byte]*verifyCall),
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

	// Deduplicate concurrent upstream probes for the same token (singleflight).
	v.mu.Lock()
	if entry, ok := v.cache[key]; ok && now.Before(entry.expiresAt) {
		v.mu.Unlock()
		return true
	}
	if v.inFlight == nil {
		v.inFlight = make(map[[32]byte]*verifyCall)
	}
	if call, active := v.inFlight[key]; active {
		v.mu.Unlock()
		call.wg.Wait()
		return call.valid
	}
	call := &verifyCall{}
	call.wg.Add(1)
	v.inFlight[key] = call
	v.mu.Unlock()

	valid := v.probeUpstream(ctx, token)

	v.mu.Lock()
	if valid {
		v.putCacheLocked(key, time.Now())
	}
	call.valid = valid
	delete(v.inFlight, key)
	v.mu.Unlock()
	call.wg.Done()

	return valid
}

func (v *Verifier) probeUpstream(ctx context.Context, token string) bool {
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
	return status == http.StatusOK
}

// putCacheLocked inserts key into v.cache while keeping it bounded without
// wiping all active entries on overflow. Caller must hold v.mu.Lock().
func (v *Verifier) putCacheLocked(key [32]byte, now time.Time) {
	if _, exists := v.cache[key]; !exists && len(v.cache) >= maxCacheEntries {
		for k, e := range v.cache {
			if !now.Before(e.expiresAt) {
				delete(v.cache, k)
			}
		}
		// Still at capacity: evict the single soonest-expiring entry.
		if len(v.cache) >= maxCacheEntries {
			var (
				oldestKey  [32]byte
				oldestTime time.Time
				found      bool
			)
			for k, e := range v.cache {
				if !found || e.expiresAt.Before(oldestTime) {
					oldestKey = k
					oldestTime = e.expiresAt
					found = true
				}
			}
			if found {
				delete(v.cache, oldestKey)
			}
		}
	}
	v.cache[key] = cacheEntry{expiresAt: now.Add(v.ttl)}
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
