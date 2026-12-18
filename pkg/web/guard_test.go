package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func guarded(t *testing.T, method, host string, hdr map[string]string) int {
	t.Helper()
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	req := httptest.NewRequestWithContext(t.Context(), method, "/", nil)
	req.Host = host
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	Guard(ok, "127.0.0.1:8765").ServeHTTP(rec, req)
	return rec.Code
}

func TestGuardHosts(t *testing.T) {
	for _, h := range []string{"127.0.0.1:8765", "localhost:8765", "[::1]:8765"} {
		if c := guarded(t, http.MethodGet, h, nil); c != http.StatusNoContent {
			t.Errorf("%s: %d", h, c)
		}
	}
	for _, h := range []string{"evil.example:8765", "127.0.0.1:9999", "127.0.0.1", ""} {
		if c := guarded(t, http.MethodGet, h, nil); c != http.StatusMisdirectedRequest {
			t.Errorf("%q: %d, want 421", h, c)
		}
	}
}

func TestGuardPost(t *testing.T) {
	const host = "127.0.0.1:8765"
	tests := []struct {
		name string
		hdr  map[string]string
		want int
	}{
		{"no headers (curl)", nil, http.StatusNoContent},
		{"same-origin", map[string]string{"Sec-Fetch-Site": "same-origin"}, http.StatusNoContent},
		{"none", map[string]string{"Sec-Fetch-Site": "none"}, http.StatusNoContent},
		{"cross-site", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"same-site", map[string]string{"Sec-Fetch-Site": "same-site"}, http.StatusForbidden},
		{"foreign origin", map[string]string{"Origin": "http://evil.example"}, http.StatusForbidden},
		{"own origin", map[string]string{"Origin": "http://127.0.0.1:8765"}, http.StatusNoContent},
		{"origin with extra port digit", map[string]string{"Origin": "http://127.0.0.1:87650"}, http.StatusForbidden},
		{"origin with host suffix", map[string]string{"Origin": "http://127.0.0.1:8765.evil.com"}, http.StatusForbidden},
		{"origin with trailing slash", map[string]string{"Origin": "http://localhost:8765/"}, http.StatusForbidden},
		{"https origin", map[string]string{"Origin": "https://127.0.0.1:8765"}, http.StatusForbidden},
		{"localhost origin", map[string]string{"Origin": "http://localhost:8765"}, http.StatusNoContent},
	}
	for _, tt := range tests {
		if c := guarded(t, http.MethodPost, host, tt.hdr); c != tt.want {
			t.Errorf("%s: %d, want %d", tt.name, c, tt.want)
		}
	}
	if c := guarded(t, http.MethodGet, host, map[string]string{"Sec-Fetch-Site": "cross-site"}); c != http.StatusNoContent {
		t.Errorf("cross-site GET: %d", c)
	}
}
