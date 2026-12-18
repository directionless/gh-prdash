package debuglog

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serve(t *testing.T, path string, hdr map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"v1.abc"`)
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "hello")
	})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	Wrap(next, logger).ServeHTTP(httptest.NewRecorder(), req)
	return buf.String()
}

func TestWrapLogsRequestAndResponse(t *testing.T) {
	out := serve(t, "/thing", map[string]string{
		"If-None-Match": `"v1.old"`,
		"Authorization": "Bearer sekrit",
	})
	for _, want := range []string{"path=/thing", "v1.old", "status=418", "bytes=5", "v1.abc"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "sekrit") {
		t.Errorf("log shows the token:\n%s", out)
	}
	if !strings.Contains(out, "Bearer <redacted>") {
		t.Errorf("log lacks the redacted Authorization:\n%s", out)
	}
}

func TestWrapSkipsProbes(t *testing.T) {
	for _, p := range []string{"/healthz", "/metrics"} {
		if out := serve(t, p, nil); out != "" {
			t.Errorf("%s logged:\n%s", p, out)
		}
	}
}
