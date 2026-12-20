package broker

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"time"
)

// certLifetime bounds the broker's certificates. A broker lives for one
// prdash run; the CA is useless once the run ends because its key is gone.
const certLifetime = 24 * time.Hour

// StartTLS is Start over HTTPS. It makes a CA for this broker alone, signs a
// certificate for host (the IP address clients dial) with it, and returns
// the CA certificate in PEM for clients to trust. The CA's private key is
// dropped once the certificate is signed and never written anywhere, so
// nothing more can be signed with it; that is the protection. The CA also
// carries an IP name constraint for host, as defence in depth.
func (b *Broker) StartTLS(ctx context.Context, host, addr string) ([]byte, error) {
	cert, caPEM, err := newCert(host, time.Now())
	if err != nil {
		return nil, fmt.Errorf("token proxy: make a certificate: %w", err)
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("token proxy: listen on %s: %w", addr, err)
	}
	b.caPEM = caPEM
	b.serve(tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}), ln.Addr())
	return caPEM, nil
}

// CACertPEM is the CA certificate clients must trust when the broker was
// started with StartTLS, else nil.
func (b *Broker) CACertPEM() []byte { return b.caPEM }

// newCert makes a throwaway CA, constrained to the IP address host, and a
// leaf certificate for host signed by it. It returns the leaf (with its key)
// and the CA certificate in PEM. host must be an IP address: the broker
// listens on the container network's gateway IP.
func newCert(host string, now time.Time) (tls.Certificate, []byte, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return tls.Certificate{}, nil, fmt.Errorf("token proxy: %q is not an IP address", host)
	}
	ca := &x509.Certificate{
		SerialNumber:                serial(),
		Subject:                     pkix.Name{CommonName: "prdash token proxy CA"},
		NotBefore:                   now.Add(-time.Minute),
		NotAfter:                    now.Add(certLifetime),
		KeyUsage:                    x509.KeyUsageCertSign,
		BasicConstraintsValid:       true,
		IsCA:                        true,
		MaxPathLenZero:              true,
		PermittedDNSDomainsCritical: true,
	}
	leaf := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: host},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(certLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	bits := 128
	if ip4 := ip.To4(); ip4 != nil {
		ip, bits = ip4, 32
	}
	ca.PermittedIPRanges = []*net.IPNet{{IP: ip, Mask: net.CIDRMask(bits, bits)}}
	leaf.IPAddresses = []net.IP{ip}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	return tls.Certificate{Certificate: [][]byte{leafDER, caDER}, PrivateKey: leafKey},
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), nil
}

func serial() *big.Int {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		panic(err) // crypto/rand doesn't fail on supported platforms
	}
	return n
}
