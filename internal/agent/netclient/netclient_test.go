package netclient

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// serverCA writes the httptest TLS server's certificate to a PEM file so the
// client can trust it (no InsecureSkipVerify anywhere).
func serverCA(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	cert := srv.Certificate()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o600); err != nil {
		t.Fatalf("write ca.pem: %v", err)
	}
	return path
}

func newTestClient(t *testing.T, srv *httptest.Server, mutate func(*Options)) *Client {
	t.Helper()
	opts := Options{
		CAFile:          serverCA(t, srv),
		ConnectTimeout:  2 * time.Second,
		ResponseTimeout: 3 * time.Second,
		Retry:           RetryOptions{MaxRetries: 2, BaseBackoff: 5 * time.Millisecond, MaxBackoff: 50 * time.Millisecond, Jitter: 0.1},
	}
	if mutate != nil {
		mutate(&opts)
	}
	c, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestTLSHandshake(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	defer srv.Close()
	c := newTestClient(t, srv, func(o *Options) { o.UserAgent = "dsc-agent/dev" })
	req, err := http.NewRequest(http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := c.Do(context.Background(), req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestTLSBelow12Rejected(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11}
	srv.StartTLS()
	defer srv.Close()
	c := newTestClient(t, srv, nil)
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	resp, err := c.Do(context.Background(), req)
	if err == nil {
		resp.Body.Close()
		t.Fatalf("Do succeeded against a TLS1.0/1.1-only server; client must reject it")
	}
}

func TestSizeLimit(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, strings.Repeat("x", 4096))
	}))
	defer srv.Close()
	c := newTestClient(t, srv, func(o *Options) { o.MaxResponseBytes = 1024 })
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	resp, err := c.Do(context.Background(), req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	if _, err := c.ReadBody(resp); err != ErrTooLarge {
		t.Fatalf("ReadBody = %v, want ErrTooLarge", err)
	}
}

func TestResponseTimeout(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(200)
	}))
	defer srv.Close()
	c := newTestClient(t, srv, func(o *Options) { o.ResponseTimeout = 50 * time.Millisecond })
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	if _, err := c.Do(context.Background(), req); err == nil {
		t.Fatalf("Do succeeded despite response timeout")
	}
}

func TestRetryOn500(t *testing.T) {
	var n int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&n, 1) < 3 {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
	}))
	defer srv.Close()
	c := newTestClient(t, srv, nil)
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	resp, err := c.Do(context.Background(), req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

func TestRetryGivesUp(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer srv.Close()
	c := newTestClient(t, srv, nil)
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	if _, err := c.Do(context.Background(), req); err == nil {
		t.Fatalf("Do succeeded against a persistently failing server")
	}
}

func TestProxyFuncNoProxy(t *testing.T) {
	if got := proxyFunc("", nil); got != nil {
		t.Fatalf("proxyFunc('') must return nil (no proxy)")
	}
}

func TestProxyFuncRoutingAndBypass(t *testing.T) {
	pf := proxyFunc("http://proxy:8080", []string{"<local>", "*.internal"})
	proxyURL := &url.URL{Scheme: "http", Host: "proxy:8080"}
	mk := func(host string) *http.Request {
		r, _ := http.NewRequest(http.MethodGet, "https://"+host+"/x", nil)
		return r
	}
	if got, _ := pf(mk("server.example.com")); got.String() != proxyURL.String() {
		t.Fatalf("proxy for external = %v", got)
	}
	if got, _ := pf(mk("localhost")); got != nil {
		t.Fatalf("proxy for localhost should be bypassed, got %v", got)
	}
	if got, _ := pf(mk("node.internal")); got != nil {
		t.Fatalf("proxy for *.internal should be bypassed, got %v", got)
	}
	if got, _ := pf(mk("127.0.0.1")); got != nil {
		t.Fatalf("proxy for loopback should be bypassed, got %v", got)
	}
}

func TestProxyRoutesThroughProxy(t *testing.T) {
	var seen int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&seen, 1)
		io.WriteString(w, "proxied")
	}))
	defer proxy.Close()
	opts := Options{
		ProxyURL:        proxy.URL,
		ResponseTimeout: 2 * time.Second,
		Retry:           RetryOptions{MaxRetries: 1, BaseBackoff: time.Millisecond, MaxBackoff: time.Millisecond},
	}
	c, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	req, _ := http.NewRequest(http.MethodGet, "http://example.invalid/path", nil)
	resp, err := c.Do(context.Background(), req)
	if err != nil {
		t.Fatalf("Do via proxy: %v", err)
	}
	defer resp.Body.Close()
	if atomic.LoadInt32(&seen) == 0 {
		t.Fatalf("proxy was not reached")
	}
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "proxied" {
		t.Fatalf("body = %q", body)
	}
}

func TestBackoffRange(t *testing.T) {
	b := newBackoff(RetryOptions{BaseBackoff: 10 * time.Millisecond, MaxBackoff: 100 * time.Millisecond, Jitter: 0.2})
	for i := 0; i < 20; i++ {
		d := b.delay(5) // 10ms << 5 = 320ms > max -> capped at 100ms
		if d < 0 || d > 100*time.Millisecond {
			t.Fatalf("delay = %v out of range", d)
		}
	}
}
