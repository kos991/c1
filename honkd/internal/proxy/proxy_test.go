package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProxySameOriginRewritesOriginRefererAndCORS(t *testing.T) {
	var gotOrigin, gotReferer, gotMethod string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotOrigin = r.Header.Get("Origin")
		gotReferer = r.Header.Get("Referer")

		// Simulate honk-core security policy: echo Origin only when it matches
		// upstream's own host.
		expectedOrigin := "http://" + r.Host
		if gotOrigin != "" && gotOrigin != expectedOrigin {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		if gotOrigin != "" {
			w.Header().Set("Access-Control-Allow-Origin", gotOrigin)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	h, err := New(upstream.URL)
	if err != nil {
		t.Fatalf("New(%q) error: %v", upstream.URL, err)
	}

	req := httptest.NewRequest(http.MethodPost, "http://192.168.8.41:9528/api/v1/nodes", strings.NewReader(`{}`))
	req.Host = "192.168.8.41:9528"
	req.Header.Set("Origin", "http://192.168.8.41:9528")
	req.Header.Set("Referer", "http://192.168.8.41:9528/ui/")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%q)", rec.Code, rec.Body.String())
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("upstream method = %q, want POST", gotMethod)
	}
	if gotOrigin != upstream.URL {
		t.Fatalf("upstream Origin = %q, want %q", gotOrigin, upstream.URL)
	}
	wantReferer := upstream.URL + "/ui/"
	if gotReferer != wantReferer {
		t.Fatalf("upstream Referer = %q, want %q", gotReferer, wantReferer)
	}
	if gotACAO := rec.Header().Get("Access-Control-Allow-Origin"); gotACAO != "http://192.168.8.41:9528" {
		t.Fatalf("response Access-Control-Allow-Origin = %q, want %q", gotACAO, "http://192.168.8.41:9528")
	}
}

func TestProxySameOriginPreservesRefererQueryFragmentAndHandlesVariants(t *testing.T) {
	tests := []struct {
		name        string
		reqHost     string
		origin      string
		referer     string
		wantRefTail string
	}{
		{
			name:        "query and fragment preserved",
			reqHost:     "192.168.8.41:9528",
			origin:      "http://192.168.8.41:9528",
			referer:     "http://192.168.8.41:9528/ui/nodes?tab=all&filter=a%20b#top",
			wantRefTail: "/ui/nodes?tab=all&filter=a%20b#top",
		},
		{
			name:        "case-insensitive host and standard http port",
			reqHost:     "router.local:80",
			origin:      "http://Router.Local",
			referer:     "http://ROUTER.LOCAL/ui/",
			wantRefTail: "/ui/",
		},
		{
			name:        "standard https port omitted in Host",
			reqHost:     "router.local",
			origin:      "https://router.local:443",
			referer:     "https://router.local:443/ui/settings?x=1",
			wantRefTail: "/ui/settings?x=1",
		},
		{
			name:        "ipv6 bracketed host with port",
			reqHost:     "[2001:DB8::1]:9528",
			origin:      "http://[2001:db8::1]:9528",
			referer:     "http://[2001:db8::1]:9528/ui/",
			wantRefTail: "/ui/",
		},
		{
			name:        "ipv6 bracketed host with standard port",
			reqHost:     "[::1]",
			origin:      "http://[::1]:80",
			referer:     "http://[::1]:80/ui/",
			wantRefTail: "/ui/",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotOrigin, gotReferer string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotOrigin = r.Header.Get("Origin")
				gotReferer = r.Header.Get("Referer")
				w.Header().Set("Access-Control-Allow-Origin", gotOrigin)
				w.WriteHeader(http.StatusOK)
			}))
			defer upstream.Close()

			h, err := New(upstream.URL)
			if err != nil {
				t.Fatalf("New(%q) error: %v", upstream.URL, err)
			}

			req := httptest.NewRequest(http.MethodPost, "/api/v1/action", nil)
			req.Host = tc.reqHost
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Referer", tc.referer)

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if gotOrigin != upstream.URL {
				t.Fatalf("upstream Origin = %q, want %q", gotOrigin, upstream.URL)
			}
			wantReferer := upstream.URL + tc.wantRefTail
			if gotReferer != wantReferer {
				t.Fatalf("upstream Referer = %q, want %q", gotReferer, wantReferer)
			}
			if gotACAO := rec.Header().Get("Access-Control-Allow-Origin"); gotACAO != tc.origin {
				t.Fatalf("response Access-Control-Allow-Origin = %q, want %q", gotACAO, tc.origin)
			}
		})
	}
}

func TestProxyCrossOriginLeftUntouched(t *testing.T) {
	var gotOrigin, gotReferer string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotOrigin = r.Header.Get("Origin")
		gotReferer = r.Header.Get("Referer")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer upstream.Close()

	h, err := New(upstream.URL)
	if err != nil {
		t.Fatalf("New(%q) error: %v", upstream.URL, err)
	}

	req := httptest.NewRequest(http.MethodPost, "http://192.168.8.41:9528/api/v1/nodes", strings.NewReader(`{}`))
	req.Host = "192.168.8.41:9528"
	req.Header.Set("Origin", "http://evil.example")
	req.Header.Set("Referer", "http://evil.example/exploit")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if gotOrigin != "http://evil.example" {
		t.Fatalf("upstream Origin = %q, want %q", gotOrigin, "http://evil.example")
	}
	if gotReferer != "http://evil.example/exploit" {
		t.Fatalf("upstream Referer = %q, want %q", gotReferer, "http://evil.example/exploit")
	}
}

func TestProxyRequestWithoutOrigin(t *testing.T) {
	var gotOrigin, gotReferer string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotOrigin = r.Header.Get("Origin")
		gotReferer = r.Header.Get("Referer")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer upstream.Close()

	h, err := New(upstream.URL)
	if err != nil {
		t.Fatalf("New(%q) error: %v", upstream.URL, err)
	}

	req := httptest.NewRequest(http.MethodGet, "http://192.168.8.41:9528/api/v1/status", nil)
	req.Host = "192.168.8.41:9528"

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if gotOrigin != "" {
		t.Fatalf("upstream Origin = %q, want empty", gotOrigin)
	}
	if gotReferer != "" {
		t.Fatalf("upstream Referer = %q, want empty", gotReferer)
	}
	if gotACAO := rec.Header().Get("Access-Control-Allow-Origin"); gotACAO != "" {
		t.Fatalf("response Access-Control-Allow-Origin = %q, want empty", gotACAO)
	}
}

func TestProxyDoesNotOverwriteNonMatchingACAO(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	h, err := New(upstream.URL)
	if err != nil {
		t.Fatalf("New(%q) error: %v", upstream.URL, err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/nodes", nil)
	req.Host = "192.168.8.41:9528"
	req.Header.Set("Origin", "http://192.168.8.41:9528")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if gotACAO := rec.Header().Get("Access-Control-Allow-Origin"); gotACAO != "*" {
		t.Fatalf("response Access-Control-Allow-Origin = %q, want %q", gotACAO, "*")
	}
}

func TestOriginMatchesHost(t *testing.T) {
	tests := []struct {
		name    string
		origin  string
		reqHost string
		want    bool
	}{
		{name: "exact ipv4 and port", origin: "http://192.168.8.41:9528", reqHost: "192.168.8.41:9528", want: true},
		{name: "case insensitive hostname", origin: "http://MyHost.Local:9528", reqHost: "myhost.local:9528", want: true},
		{name: "http implicit vs explicit 80", origin: "http://example.com", reqHost: "example.com:80", want: true},
		{name: "http explicit 80 vs implicit", origin: "http://example.com:80", reqHost: "example.com", want: true},
		{name: "https implicit vs explicit 443", origin: "https://example.com", reqHost: "example.com:443", want: true},
		{name: "https explicit 443 vs implicit", origin: "https://example.com:443", reqHost: "example.com", want: true},
		{name: "ipv6 bracketed with port", origin: "http://[::1]:9528", reqHost: "[::1]:9528", want: true},
		{name: "ipv6 bracketed case insensitive", origin: "http://[2001:db8::1]", reqHost: "[2001:DB8::1]:80", want: true},
		{name: "http scheme with 443 mismatch", origin: "http://example.com:443", reqHost: "example.com", want: false},
		{name: "https scheme with 80 mismatch", origin: "https://example.com:80", reqHost: "example.com", want: false},
		{name: "different port", origin: "http://192.168.8.41:9528", reqHost: "192.168.8.41:8080", want: false},
		{name: "different host", origin: "http://evil.example", reqHost: "192.168.8.41:9528", want: false},
		{name: "null origin", origin: "null", reqHost: "192.168.8.41:9528", want: false},
		{name: "userinfo spoofing rejected", origin: "http://evil.example@192.168.8.41:9528", reqHost: "192.168.8.41:9528", want: false},
		{name: "non-http scheme rejected", origin: "ftp://192.168.8.41:9528", reqHost: "192.168.8.41:9528", want: false},
		{name: "empty reqHost", origin: "http://192.168.8.41:9528", reqHost: "", want: false},
		{name: "malformed origin", origin: "http://[::1", reqHost: "[::1]:9528", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := originMatchesHost(tc.origin, tc.reqHost); got != tc.want {
				t.Fatalf("originMatchesHost(%q, %q) = %v, want %v", tc.origin, tc.reqHost, got, tc.want)
			}
		})
	}
}
