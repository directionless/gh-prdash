package broker

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStartTLS(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.URL.Path+" "+r.Header.Get("Authorization"))
	}))
	t.Cleanup(up.Close)
	b, err := New(map[string]string{"a": up.URL + "/base"})
	if err != nil {
		t.Fatal(err)
	}
	b.proxies["a"].Transport = up.Client().Transport
	caPEM, err := b.StartTLS(t.Context(), "127.0.0.1", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	if !strings.HasPrefix(b.URL(), "https://127.0.0.1:") || string(b.CACertPEM()) != string(caPEM) {
		t.Fatalf("URL %q, CA %d bytes", b.URL(), len(b.CACertPEM()))
	}
	if _, err := b.Grant("a", "ph-0123456789abcdef0123456789abcdef", "real-secret", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("CA PEM doesn't parse")
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, b.URL()+"/a/x", nil)
	req.Header.Set("Authorization", "Bearer ph-0123456789abcdef0123456789abcdef")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "/base/x Bearer real-secret" {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}

	// Without the CA, the certificate isn't trusted.
	plain, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, b.URL()+"/a/x", nil)
	if resp, err := http.DefaultClient.Do(plain); err == nil {
		_ = resp.Body.Close()
		t.Error("a client without the CA connected")
	}
}

func TestNewCertConstrained(t *testing.T) {
	now := time.Now()
	cert, caPEM, err := newCert("192.168.64.1", now)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(caPEM)
	ca, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !ca.IsCA || !ca.MaxPathLenZero || len(ca.PermittedIPRanges) != 1 || !ca.PermittedIPRanges[0].IP.Equal(net.ParseIP("192.168.64.1")) {
		t.Errorf("CA = IsCA %v, MaxPathLenZero %v, ranges %v", ca.IsCA, ca.MaxPathLenZero, ca.PermittedIPRanges)
	}
	if ca.NotAfter.Sub(now) > certLifetime+time.Minute {
		t.Errorf("CA lasts until %v", ca.NotAfter)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "192.168.64.1"}); err != nil {
		t.Errorf("leaf doesn't verify for its IP: %v", err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "192.168.64.2"}); err == nil {
		t.Error("leaf verifies for another IP")
	}
	if leaf.IsCA || leaf.NotAfter.Sub(now) > certLifetime+time.Minute || now.Sub(ca.NotBefore) > 2*time.Minute {
		t.Errorf("leaf IsCA %v until %v; CA from %v", leaf.IsCA, leaf.NotAfter, ca.NotBefore)
	}
	if _, _, err := newCert("proxy.example", now); err == nil {
		t.Error("newCert accepted a host name")
	}
}
