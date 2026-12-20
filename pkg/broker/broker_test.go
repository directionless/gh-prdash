package broker

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// start runs a broker in front of two TLS upstreams that echo the auth
// header and path they got.
func start(t *testing.T) (*Broker, map[string]*httptest.Server) {
	t.Helper()
	ups := map[string]*httptest.Server{}
	raw := map[string]string{}
	for _, name := range []string{"a", "b"} {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, name+" "+r.URL.Path+" "+r.Header.Get("Authorization")+r.Header.Get("X-Api-Key"))
		}))
		t.Cleanup(srv.Close)
		ups[name], raw[name] = srv, srv.URL+"/base"
	}
	b, err := New(raw)
	if err != nil {
		t.Fatal(err)
	}
	for name, srv := range ups {
		b.proxies[name].Transport = srv.Client().Transport
	}
	if err := b.Start(t.Context(), "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return b, ups
}

func get(t *testing.T, url, header, value string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if header != "" {
		req.Header.Set(header, value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestBrokerSwapsGrantedPlaceholder(t *testing.T) {
	b, _ := start(t)
	ph, err := Placeholder("ph-")
	if err != nil {
		t.Fatal(err)
	}
	revoke, err := b.Grant("a", ph, "real-secret", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	code, body := get(t, b.URL()+"/a/v1/messages", "Authorization", "Bearer "+ph)
	if code != http.StatusOK || body != "a /base/v1/messages Bearer real-secret" {
		t.Fatalf("%d %q", code, body)
	}
	code, body = get(t, b.URL()+"/a/x", "X-Api-Key", ph)
	if code != http.StatusOK || body != "a /base/x real-secret" {
		t.Fatalf("x-api-key: %d %q", code, body)
	}

	// Another upstream, a revoked grant, or no grant at all: refused.
	if code, body := get(t, b.URL()+"/b/x", "Authorization", "Bearer "+ph); code != http.StatusForbidden || strings.Contains(body, "real-secret") {
		t.Errorf("other upstream: %d %q", code, body)
	}
	revoke()
	if code, _ := get(t, b.URL()+"/a/x", "Authorization", "Bearer "+ph); code != http.StatusForbidden {
		t.Errorf("revoked: %d", code)
	}
	if code, _ := get(t, b.URL()+"/a/x", "", ""); code != http.StatusForbidden {
		t.Errorf("no credential: %d", code)
	}
	if code, _ := get(t, b.URL()+"/a/x", "Authorization", "Bearer real-secret"); code != http.StatusForbidden {
		t.Errorf("real token sent to the broker: %d", code)
	}
	if code, _ := get(t, b.URL()+"/nope/x", "Authorization", "Bearer "+ph); code != http.StatusNotFound {
		t.Errorf("unknown upstream: %d", code)
	}
}

func TestBrokerRefusesMixedHeaders(t *testing.T) {
	b, _ := start(t)
	ph, _ := Placeholder("ph-")
	if _, err := b.Grant("a", ph, "real", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, b.URL()+"/a/x", nil)
	req.Header.Set("Authorization", "Bearer "+ph)
	req.Header.Set("X-Api-Key", "something-else")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestGrantAndNew(t *testing.T) {
	b, err := New(map[string]string{"a": "https://example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Grant("zzz", "placeholder-long-enough", "r", time.Now().Add(time.Hour)); err == nil {
		t.Error("unknown upstream granted")
	}
	if _, err := b.Grant("a", "short", "r", time.Now().Add(time.Hour)); err == nil {
		t.Error("short placeholder granted")
	}
	if _, err := b.Grant("a", "placeholder-long-enough", "r", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Grant("a", "placeholder-long-enough", "r", time.Now().Add(time.Hour)); err == nil {
		t.Error("placeholder granted twice")
	}
	if _, err := b.Grant("a", "another-placeholder-1", "r", time.Now()); err == nil {
		t.Error("already-expired grant accepted")
	}
	if _, err := New(map[string]string{"a": "http://example.com"}); err == nil {
		t.Error("plain http upstream accepted")
	}
}

func TestBrokerGrantExpires(t *testing.T) {
	b, _ := start(t)
	var clock atomic.Int64 // the handler runs in another goroutine
	now := time.Now()
	clock.Store(now.UnixNano())
	b.now = func() time.Time { return time.Unix(0, clock.Load()) }
	ph, _ := Placeholder("ph-")
	if _, err := b.Grant("a", ph, "real", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if code, _ := get(t, b.URL()+"/a/x", "Authorization", "Bearer "+ph); code != http.StatusOK {
		t.Fatalf("before expiry: %d", code)
	}
	clock.Store(now.Add(time.Minute).UnixNano())
	if code, body := get(t, b.URL()+"/a/x", "Authorization", "Bearer "+ph); code != http.StatusForbidden || !strings.Contains(body, "expired") {
		t.Fatalf("at expiry: %d %q", code, body)
	}
	b.mu.Lock()
	g := b.grants[ph]
	used, refused := g.used, g.refused
	b.mu.Unlock()
	if used != 1 || refused != 1 {
		t.Errorf("used %d refused %d", used, refused)
	}
}
