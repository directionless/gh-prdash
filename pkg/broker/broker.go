// Package broker is a credential-brokering reverse proxy for engine
// containers. A container gets a placeholder in place of each sign-in
// token and is pointed at the broker; the broker swaps the placeholder for
// the real token and forwards the request to that token's upstream. A
// placeholder works only through the broker, only for its upstream, and
// only until its grant is revoked at the end of the run, so a container
// that leaks one leaks nothing lasting.
package broker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"
)

// authHeaders are the headers a token travels in. Anything else that
// mentions a placeholder is forwarded as is: it gets the upstream nothing.
var authHeaders = []string{"Authorization", "X-Api-Key"}

// Broker forwards /<upstream>/<path> to that upstream's URL plus <path>.
type Broker struct {
	upstreams map[string]*url.URL
	proxies   map[string]*httputil.ReverseProxy

	mu     sync.Mutex
	grants map[string]*grant // placeholder → grant
	now    func() time.Time  // tests replace it

	addr  net.Addr
	tls   bool   // serving HTTPS (StartTLS)
	caPEM []byte // the CA clients must trust, with StartTLS
	srv   *http.Server
}

type grant struct {
	upstream, token string
	expires         time.Time
	used, refused   int // requests forwarded, and refused (expired or wrong upstream)
}

// New makes a broker for upstreams, a map of name to base URL. Names are
// the first path segment of requests to the broker.
func New(upstreams map[string]string) (*Broker, error) {
	b := &Broker{
		upstreams: map[string]*url.URL{},
		proxies:   map[string]*httputil.ReverseProxy{},
		grants:    map[string]*grant{},
		now:       time.Now,
	}
	for name, raw := range upstreams {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, fmt.Errorf("broker upstream %s: %q must be an https URL", name, raw)
		}
		b.upstreams[name] = u
		b.proxies[name] = &httputil.ReverseProxy{
			Rewrite: func(r *httputil.ProxyRequest) {
				r.SetURL(u)
				// SetURL joins the paths; the upstream prefix is stripped in ServeHTTP.
			},
			FlushInterval: -1, // stream responses (SSE) as they arrive
			// Status and path only: never headers or bodies.
			ModifyResponse: func(resp *http.Response) error {
				slog.Debug("token proxy response", "upstream", name, "status", resp.StatusCode, "path", resp.Request.URL.Path)
				return nil
			},
			ErrorLog: slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
		}
	}
	return b, nil
}

// Start listens on addr (host:port; port 0 picks one) and serves in the
// background until Close.
func (b *Broker) Start(ctx context.Context, addr string) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("token proxy: listen on %s: %w", addr, err)
	}
	b.serve(ln, ln.Addr())
	return nil
}

// serve serves ln in the background until Close. addr is the address
// clients reach, for URL.
func (b *Broker) serve(ln net.Listener, addr net.Addr) {
	b.addr = addr
	b.tls = b.caPEM != nil
	b.srv = &http.Server{Handler: b, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := b.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("token proxy stopped", "err", err)
		}
	}()
}

// URL is the broker's base URL once started: http://host:port, or
// https://host:port after StartTLS.
func (b *Broker) URL() string {
	if b.tls {
		return "https://" + b.addr.String()
	}
	return "http://" + b.addr.String()
}

// Close stops the broker and forgets every grant.
func (b *Broker) Close() error {
	b.mu.Lock()
	clear(b.grants)
	b.mu.Unlock()
	if b.srv == nil {
		return nil
	}
	return b.srv.Close()
}

// Placeholder is a fresh random placeholder: prefix plus 32 hex digits.
func Placeholder(prefix string) (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("token proxy placeholder: %w", err)
	}
	return prefix + hex.EncodeToString(buf), nil
}

// Grant makes placeholder stand for token on upstream until expires or
// until the returned revoke is called, whichever comes first. Revoke logs
// how many requests the grant forwarded: the sign the engine really went
// through the broker.
func (b *Broker) Grant(upstream, placeholder, token string, expires time.Time) (revoke func(), err error) {
	if _, ok := b.upstreams[upstream]; !ok {
		return nil, fmt.Errorf("token proxy: no upstream %q", upstream)
	}
	if len(placeholder) < 16 || token == "" {
		return nil, errors.New("token proxy: placeholder too short or token empty")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.grants[placeholder]; ok {
		return nil, errors.New("token proxy: placeholder already granted")
	}
	if !expires.After(b.now()) {
		return nil, errors.New("token proxy: grant would already be expired")
	}
	g := &grant{upstream: upstream, token: token, expires: expires}
	b.grants[placeholder] = g
	return func() {
		b.mu.Lock()
		_, live := b.grants[placeholder]
		delete(b.grants, placeholder)
		used, refused := g.used, g.refused
		b.mu.Unlock()
		if !live {
			return
		}
		if used == 0 {
			slog.Warn("token proxy grant ended unused: the engine never reached the proxy", "upstream", upstream, "refused", refused)
			return
		}
		slog.Info("token proxy grant ended", "upstream", upstream, "requests", used, "refused", refused)
	}, nil
}

// ServeHTTP forwards a request whose auth headers carry a live placeholder
// for the upstream it names, with the real token in its place. Anything
// else is refused: no upstream, no placeholder, an unknown, revoked or
// expired one, or one granted for another upstream.
func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	proxy, ok := b.proxies[name]
	if !ok {
		http.Error(w, "token proxy: unknown upstream", http.StatusNotFound)
		return
	}
	var swapped *grant
	for _, h := range authHeaders {
		v := r.Header.Get(h)
		if v == "" {
			continue
		}
		scheme, tok, hasScheme := strings.Cut(v, " ")
		if !hasScheme {
			scheme, tok = "", v
		}
		b.mu.Lock()
		g, ok := b.grants[tok]
		expired := ok && !b.now().Before(g.expires)
		refuse := !ok || g.upstream != name || expired
		var secret string
		if ok && refuse {
			g.refused++
		} else if ok {
			secret = g.token
		}
		b.mu.Unlock()
		if refuse {
			why := "not granted for this upstream"
			if expired {
				why = "expired"
			}
			slog.Warn("token proxy refused a request", "upstream", name, "path", r.URL.Path, "header", h, "why", why)
			http.Error(w, "token proxy: credential "+why, http.StatusForbidden)
			return
		}
		if hasScheme {
			r.Header.Set(h, scheme+" "+secret)
		} else {
			r.Header.Set(h, secret)
		}
		swapped = g
	}
	if swapped == nil {
		slog.Warn("token proxy refused a request without credentials", "upstream", name, "path", r.URL.Path)
		http.Error(w, "token proxy: no credential", http.StatusForbidden)
		return
	}
	b.mu.Lock()
	swapped.used++
	b.mu.Unlock()
	slog.Debug("token proxy", "upstream", name, "method", r.Method, "path", "/"+rest)
	r.URL.Path = "/" + rest
	r.URL.RawPath = ""
	proxy.ServeHTTP(w, r)
}
