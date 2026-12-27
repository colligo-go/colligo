package enafake

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Environment is what makes a program of its own process meet this server
// in place of the internet, as HTTPClient does inside the test.
func (s *Server) Environment() []string { return Proxy(s.t, http.HandlerFunc(s.serve)) }

// Proxy answers for every HTTPS host with serve, which finds the host that was
// asked in X-Original-Host, and gives the variables that lead a program to it:
// its address and the certificate of an authority that lives as long as the test.
func Proxy(t *testing.T, serve http.Handler) []string {
	t.Helper()
	ca := newAuthority(t)
	arrived := &arrivals{conns: make(chan net.Conn), closed: make(chan struct{})}
	arrived.stop = sync.OnceFunc(func() { close(arrived.closed) })
	inner := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		req.Header.Set("X-Original-Host", strings.TrimSuffix(req.Host, ":443"))
		serve.ServeHTTP(w, req)
	}))
	inner.Listener.Close()
	inner.Listener = arrived
	inner.TLS = &tls.Config{GetCertificate: ca.certificateOf, NextProtos: []string{"http/1.1"}}
	inner.StartTLS()
	outer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodConnect {
			http.Error(w, "only HTTPS goes through here", http.StatusBadGateway)
			return
		}
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		if _, err := conn.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n")); err != nil {
			conn.Close()
			return
		}
		arrived.give(conn)
	}))
	t.Cleanup(func() {
		outer.Close()
		inner.Close()
	})
	return []string{
		"HTTPS_PROXY=" + outer.URL, "https_proxy=" + outer.URL, "HTTP_PROXY=" + outer.URL, "http_proxy=" + outer.URL, "NO_PROXY=", "no_proxy=",
		"SSL_CERT_FILE=" + ca.bundle, "CURL_CA_BUNDLE=" + ca.bundle, "WGETRC=" + ca.wgetrc,
	}
}

type arrivals struct {
	conns  chan net.Conn
	closed chan struct{}
	stop   func()
}

func (a *arrivals) give(conn net.Conn) {
	select {
	case a.conns <- conn:
	case <-a.closed:
		conn.Close()
	}
}

func (a *arrivals) Accept() (net.Conn, error) {
	select {
	case conn := <-a.conns:
		return conn, nil
	case <-a.closed:
		return nil, net.ErrClosed
	}
}

func (a *arrivals) Close() error {
	a.stop()
	return nil
}

func (a *arrivals) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }

type authority struct {
	cert   *x509.Certificate
	key    *ecdsa.PrivateKey
	bundle string
	wgetrc string
}

func newAuthority(t *testing.T) *authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "a test of colligo"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ca := &authority{cert: cert, key: key, bundle: filepath.Join(dir, "authority.pem"), wgetrc: filepath.Join(dir, "wgetrc")}
	for name, content := range map[string][]byte{
		ca.bundle: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		ca.wgetrc: []byte("ca_certificate = " + ca.bundle + "\n"),
	} {
		if err := os.WriteFile(name, content, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return ca
}

func (a *authority) certificateOf(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: hello.ServerName}, DNSNames: []string{hello.ServerName},
		NotBefore: a.cert.NotBefore, NotAfter: a.cert.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, a.cert, &a.key.PublicKey, a.key)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: a.key}, nil
}
