// Package debuglog logs each HTTP request and response in full, for -debug.
// Not for production: it logs every header.
package debuglog

import (
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Wrap logs every request to next, except health and metrics probes, at
// Debug level: method, path, client, request headers, then status, response
// headers, size and duration. Authorization values are redacted.
func Wrap(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		logger.Debug("http request", "method", r.Method, "path", r.URL.Path, "query", r.URL.RawQuery,
			"remote", r.RemoteAddr, "headers", headers(r.Header))
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		logger.Debug("http response", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"bytes", rec.bytes, "duration", time.Since(start).Round(time.Millisecond),
			"headers", headers(w.Header()))
	})
}

// headers renders h as "Key:value" pairs in key order, one string.
func headers(h http.Header) string {
	keys := make([]string, 0, len(h))
	for k := range h {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		for _, v := range h[k] {
			if k == "Authorization" {
				v = redact(v)
			}
			if b.Len() > 0 {
				b.WriteString(" ")
			}
			b.WriteString(k + ":" + v)
		}
	}
	return b.String()
}

// redact keeps the scheme of an Authorization value and hides the rest.
func redact(v string) string {
	if scheme, _, ok := strings.Cut(v, " "); ok {
		return scheme + " <redacted>"
	}
	return "<redacted>"
}

type recorder struct {
	http.ResponseWriter
	status int
	bytes  int
	wrote  bool
}

func (r *recorder) WriteHeader(code int) {
	if !r.wrote {
		r.status, r.wrote = code, true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	r.wrote = true
	n, err := r.ResponseWriter.Write(b)
	r.bytes += n
	return n, err
}
