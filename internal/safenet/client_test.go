package safenet

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testPublicIP = "93.184.216.34"

type fakeResolver struct {
	mu      sync.Mutex
	records map[string][][]netip.Addr // sequence of responses per host; repeats last entry
	calls   map[string]int
}

func newStaticResolver(m map[string][]string) *fakeResolver {
	records := make(map[string][][]netip.Addr, len(m))
	for host, ipStrs := range m {
		addrs := make([]netip.Addr, 0, len(ipStrs))
		for _, s := range ipStrs {
			addrs = append(addrs, netip.MustParseAddr(s))
		}
		records[strings.ToLower(host)] = [][]netip.Addr{addrs}
	}
	return &fakeResolver{
		records: records,
		calls:   make(map[string]int),
	}
}

func (r *fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := strings.ToLower(host)
	idx := r.calls[key]
	r.calls[key] = idx + 1

	seq, ok := r.records[key]
	if !ok || len(seq) == 0 {
		return nil, fmt.Errorf("no test dns record for %s", host)
	}
	if idx >= len(seq) {
		idx = len(seq) - 1
	}
	out := make([]netip.Addr, len(seq[idx]))
	copy(out, seq[idx])
	return out, nil
}

func (r *fakeResolver) CallCount(host string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[strings.ToLower(host)]
}

type wrappedAddrConn struct {
	net.Conn
	remote net.Addr
}

func (c *wrappedAddrConn) RemoteAddr() net.Addr {
	return c.remote
}

type bridgeDialer struct {
	mu           sync.Mutex
	routes       map[string]string // fake public "ip:port" -> local "127.0.0.1:port"
	overridePeer net.Addr          // optional override for RemoteAddr (e.g. to test post-connect check)
	calls        []string
}

func newBridgeDialer(fakeAddr, localAddr string) *bridgeDialer {
	return &bridgeDialer{
		routes: map[string]string{fakeAddr: localAddr},
	}
}

func (d *bridgeDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d.mu.Lock()
	d.calls = append(d.calls, address)
	localTarget, ok := d.routes[address]
	overridePeer := d.overridePeer
	d.mu.Unlock()

	if !ok {
		return nil, fmt.Errorf("unexpected dial target %s", address)
	}

	var nd net.Dialer
	conn, err := nd.DialContext(ctx, network, localTarget)
	if err != nil {
		return nil, err
	}

	if overridePeer != nil {
		return &wrappedAddrConn{Conn: conn, remote: overridePeer}, nil
	}

	host, portStr, err := net.SplitHostPort(address)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	port, err := net.LookupPort("tcp", portStr)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &wrappedAddrConn{
		Conn:   conn,
		remote: &net.TCPAddr{IP: net.ParseIP(host), Port: port},
	}, nil
}

func (d *bridgeDialer) CallCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.calls)
}

func (d *bridgeDialer) Calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, len(d.calls))
	copy(out, d.calls)
	return out
}

func serverPort(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("SplitHostPort(%q): %v", srv.Listener.Addr().String(), err)
	}
	return port
}

func makeSelfSignedCert(t *testing.T, dnsNames ...string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: dnsNames[0]},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:              dnsNames,
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("CreateCertificate: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("ParseCertificate: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	tlsCert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  key,
		Leaf:        cert,
	}
	return tlsCert, pool
}

func TestSafeClient_AllowedFetch(t *testing.T) {
	var gotHeaders http.Header
	var gotHost string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header.Clone()
		gotHost = r.Host
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello-safenet"))
	}))
	defer srv.Close()

	port := serverPort(t, srv)
	fakeTarget := net.JoinHostPort(testPublicIP, port)
	resolver := newStaticResolver(map[string][]string{
		"files.example.test": {testPublicIP},
	})
	dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
	client := NewSafeClientWithDeps(Config{}, resolver, dialer)

	resp, err := client.Fetch(context.Background(), "http://files.example.test:"+port+"/download/test.txt")
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(body) != "hello-safenet" {
		t.Fatalf("body = %q, want %q", string(body), "hello-safenet")
	}
	if gotHost != "files.example.test:"+port {
		t.Fatalf("Host = %q, want %q", gotHost, "files.example.test:"+port)
	}
	if got := gotHeaders.Get("Accept-Encoding"); got != "identity" {
		t.Fatalf("Accept-Encoding = %q, want %q", got, "identity")
	}
	if got := gotHeaders.Get("User-Agent"); got != defaultUserAgent {
		t.Fatalf("User-Agent = %q, want %q", got, defaultUserAgent)
	}
	if got := gotHeaders.Get("Accept"); got != "*/*" {
		t.Fatalf("Accept = %q, want %q", got, "*/*")
	}
	if got := gotHeaders.Get("Connection"); got != "close" {
		t.Fatalf("Connection = %q, want %q", got, "close")
	}
	for k := range gotHeaders {
		switch k {
		case "User-Agent", "Accept", "Accept-Encoding", "Connection":
		default:
			t.Fatalf("unexpected request header %q: %v", k, gotHeaders[k])
		}
	}
	if dialer.CallCount() != 1 {
		t.Fatalf("dialer call count = %d, want 1", dialer.CallCount())
	}
}

func TestSafeClient_TLSAndSNI(t *testing.T) {
	tlsCert, rootPool := makeSelfSignedCert(t, "files.example.test")

	var mu sync.Mutex
	var gotSNI string

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("tls-ok"))
	}))
	srv.TLS = &tls.Config{
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			mu.Lock()
			gotSNI = hello.ServerName
			mu.Unlock()
			return &tlsCert, nil
		},
	}
	srv.StartTLS()
	defer srv.Close()

	port := serverPort(t, srv)
	fakeTarget := net.JoinHostPort(testPublicIP, port)
	resolver := newStaticResolver(map[string][]string{
		"files.example.test": {testPublicIP},
	})
	dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
	client := NewSafeClientWithDeps(Config{TLSRootCAs: rootPool}, resolver, dialer)

	resp, err := client.Fetch(context.Background(), "https://files.example.test:"+port+"/secure.bin")
	if err != nil {
		t.Fatalf("TLS Fetch failed: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(body) != "tls-ok" {
		t.Fatalf("body = %q, want %q", string(body), "tls-ok")
	}

	mu.Lock()
	sni := gotSNI
	mu.Unlock()
	if sni != "files.example.test" {
		t.Fatalf("ClientHello ServerName = %q, want %q", sni, "files.example.test")
	}

	// Verify production constructor ignores caller-provided TLSRootCAs.
	prod := NewSafeClient(Config{TLSRootCAs: rootPool})
	tr, ok := prod.client.Transport.(*http.Transport)
	if !ok || tr.TLSClientConfig == nil {
		t.Fatalf("expected *http.Transport with TLSClientConfig")
	}
	if tr.TLSClientConfig.RootCAs != nil {
		t.Fatalf("NewSafeClient must not retain custom TLSRootCAs")
	}
}

func TestSafeClient_DNSBlockedAndMixed(t *testing.T) {
	blockedCases := []struct {
		name string
		ips  []string
	}{
		{name: "loopback ipv4", ips: []string{"127.0.0.1"}},
		{name: "metadata ipv4", ips: []string{"169.254.169.254"}},
		{name: "private 10/8", ips: []string{"10.0.0.1"}},
		{name: "cgnat 100.100.100.200", ips: []string{"100.100.100.200"}},
		{name: "loopback ipv6", ips: []string{"::1"}},
		{name: "aws ipv6 metadata", ips: []string{"fd00:ec2::254"}},
		{name: "mixed public and loopback", ips: []string{testPublicIP, "127.0.0.1"}},
		{name: "mixed loopback and public", ips: []string{"127.0.0.1", testPublicIP}},
	}

	for _, tc := range blockedCases {
		t.Run(tc.name, func(t *testing.T) {
			resolver := newStaticResolver(map[string][]string{
				"evil.example.test": tc.ips,
			})
			dialer := &bridgeDialer{routes: map[string]string{}}
			client := NewSafeClientWithDeps(Config{}, resolver, dialer)

			resp, err := client.Fetch(context.Background(), "http://evil.example.test/secret")
			if resp != nil {
				_ = resp.Body.Close()
				t.Fatalf("expected nil response")
			}
			if !errors.Is(err, ErrBlockedIP) {
				t.Fatalf("Fetch err = %v, want ErrBlockedIP", err)
			}
			if dialer.CallCount() != 0 {
				t.Fatalf("dialer was called %d times, want 0", dialer.CallCount())
			}
		})
	}
}

func TestSafeClient_DNSRebindingPinnedToSingleLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("pinned-ok"))
	}))
	defer srv.Close()

	port := serverPort(t, srv)
	fakeTarget := net.JoinHostPort(testPublicIP, port)
	resolver := &fakeResolver{
		records: map[string][][]netip.Addr{
			"rebind.example.test": {
				{netip.MustParseAddr(testPublicIP)},
				{netip.MustParseAddr("127.0.0.1")},
			},
		},
		calls: make(map[string]int),
	}
	dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
	client := NewSafeClientWithDeps(Config{}, resolver, dialer)

	resp, err := client.Fetch(context.Background(), "http://rebind.example.test:"+port+"/file")
	if err != nil {
		t.Fatalf("Fetch failed: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(body) != "pinned-ok" {
		t.Fatalf("body = %q, want %q", string(body), "pinned-ok")
	}
	if got := resolver.CallCount("rebind.example.test"); got != 1 {
		t.Fatalf("DNS lookup count = %d, want 1", got)
	}
	if calls := dialer.Calls(); len(calls) != 1 || calls[0] != fakeTarget {
		t.Fatalf("dialer calls = %v, want [%s]", calls, fakeTarget)
	}
}

func TestSafeClient_PostConnectRemoteAddrCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("should-not-read"))
	}))
	defer srv.Close()

	port := serverPort(t, srv)
	fakeTarget := net.JoinHostPort(testPublicIP, port)
	resolver := newStaticResolver(map[string][]string{
		"files.example.test": {testPublicIP},
	})
	dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
	dialer.overridePeer = &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8080}

	client := NewSafeClientWithDeps(Config{}, resolver, dialer)
	resp, err := client.Fetch(context.Background(), "http://files.example.test:"+port+"/file")
	if resp != nil {
		_ = resp.Body.Close()
		t.Fatalf("expected nil response")
	}
	if !errors.Is(err, ErrBlockedIP) {
		t.Fatalf("Fetch err = %v, want ErrBlockedIP", err)
	}
}

func TestSafeClient_RedirectToPrivateDNSHostBlocked(t *testing.T) {
	var srvPort string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://internal-dns.example.test:"+srvPort+"/secret", http.StatusFound)
	}))
	defer srv.Close()
	srvPort = serverPort(t, srv)

	fakeTarget := net.JoinHostPort(testPublicIP, srvPort)
	resolver := newStaticResolver(map[string][]string{
		"files.example.test":        {testPublicIP},
		"internal-dns.example.test": {"10.0.0.42"},
	})
	dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
	client := NewSafeClientWithDeps(Config{}, resolver, dialer)

	resp, err := client.Fetch(context.Background(), "http://files.example.test:"+srvPort+"/start")
	if resp != nil {
		_ = resp.Body.Close()
		t.Fatalf("expected nil response")
	}
	if !errors.Is(err, ErrBlockedIP) {
		t.Fatalf("Fetch err = %v, want ErrBlockedIP", err)
	}
	// Dialer was only called once for the initial public host, never for the redirected private host.
	if dialer.CallCount() != 1 {
		t.Fatalf("dialer call count = %d, want 1", dialer.CallCount())
	}
}

func TestSafeClient_RedirectChainsAndLimits(t *testing.T) {
	var seenReferer atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "" {
			seenReferer.Store(true)
		}
		switch r.URL.Path {
		case "/hop0":
			http.Redirect(w, r, "/hop1", http.StatusFound)
		case "/hop1":
			http.Redirect(w, r, "/hop2", http.StatusFound)
		case "/hop2":
			_, _ = w.Write([]byte("final-2-hops"))
		case "/hop3-start":
			http.Redirect(w, r, "/hop3-1", http.StatusFound)
		case "/hop3-1":
			http.Redirect(w, r, "/hop3-2", http.StatusFound)
		case "/hop3-2":
			http.Redirect(w, r, "/hop3-3", http.StatusFound)
		case "/hop3-3":
			_, _ = w.Write([]byte("unreachable"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	port := serverPort(t, srv)
	fakeTarget := net.JoinHostPort(testPublicIP, port)
	resolver := newStaticResolver(map[string][]string{
		"files.example.test": {testPublicIP},
	})
	dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
	client := NewSafeClientWithDeps(Config{MaxRedirects: 2}, resolver, dialer)

	// 2 hops succeeds
	resp, err := client.Fetch(context.Background(), "http://files.example.test:"+port+"/hop0")
	if err != nil {
		t.Fatalf("2-hop Fetch failed: %v", err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(body) != "final-2-hops" {
		t.Fatalf("body = %q, want %q", string(body), "final-2-hops")
	}
	if seenReferer.Load() {
		t.Fatalf("Referer header should have been stripped on redirect")
	}

	// 3 hops fails with ErrTooManyRedirects
	resp, err = client.Fetch(context.Background(), "http://files.example.test:"+port+"/hop3-start")
	if resp != nil {
		_ = resp.Body.Close()
		t.Fatalf("expected nil response on too many redirects")
	}
	if !errors.Is(err, ErrTooManyRedirects) {
		t.Fatalf("3-hop Fetch err = %v, want ErrTooManyRedirects", err)
	}
}

func TestSafeClient_RedirectProtocolDowngrade(t *testing.T) {
	tlsCert, rootPool := makeSelfSignedCert(t, "files.example.test")
	var port string

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://files.example.test:"+port+"/downgraded", http.StatusFound)
	}))
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{tlsCert},
	}
	srv.StartTLS()
	defer srv.Close()

	port = serverPort(t, srv)
	fakeTarget := net.JoinHostPort(testPublicIP, port)
	resolver := newStaticResolver(map[string][]string{
		"files.example.test": {testPublicIP},
	})
	dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
	client := NewSafeClientWithDeps(Config{TLSRootCAs: rootPool}, resolver, dialer)

	resp, err := client.Fetch(context.Background(), "https://files.example.test:"+port+"/start")
	if resp != nil {
		_ = resp.Body.Close()
		t.Fatalf("expected nil response on downgrade")
	}
	if !errors.Is(err, ErrProtocolDowngrade) {
		t.Fatalf("Fetch err = %v, want ErrProtocolDowngrade", err)
	}
}

func TestSafeClient_InvalidRedirects(t *testing.T) {
	cases := []struct {
		name      string
		location  string
		wantInner error
	}{
		{
			name:      "redirect to userinfo",
			location:  "http://user:pass@files.example.test:8080/next",
			wantInner: ErrInvalidURL,
		},
		{
			name:      "redirect to ftp scheme",
			location:  "ftp://files.example.test/file.bin",
			wantInner: ErrInvalidURL,
		},
		{
			name:      "redirect to file scheme",
			location:  "file:///etc/passwd",
			wantInner: ErrInvalidURL,
		},
		{
			name:      "redirect to non-canonical ip",
			location:  "http://0x7f.0.0.1/secret",
			wantInner: ErrBlockedHost,
		},
		{
			name:      "redirect to loopback ip literal",
			location:  "http://127.0.0.1/secret",
			wantInner: ErrBlockedIP,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", tc.location)
				w.WriteHeader(http.StatusFound)
			}))
			defer srv.Close()

			port := serverPort(t, srv)
			fakeTarget := net.JoinHostPort(testPublicIP, port)
			resolver := newStaticResolver(map[string][]string{
				"files.example.test": {testPublicIP},
			})
			dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
			client := NewSafeClientWithDeps(Config{}, resolver, dialer)

			resp, err := client.Fetch(context.Background(), "http://files.example.test:"+port+"/start")
			if resp != nil {
				_ = resp.Body.Close()
				t.Fatalf("expected nil response")
			}
			if !errors.Is(err, ErrInvalidRedirect) {
				t.Fatalf("Fetch err = %v, want ErrInvalidRedirect", err)
			}
			if !errors.Is(err, tc.wantInner) {
				t.Fatalf("Fetch err = %v, want inner %v", err, tc.wantInner)
			}
			if dialer.CallCount() != 1 {
				t.Fatalf("dialer call count = %d, want 1", dialer.CallCount())
			}
		})
	}
}

func TestSafeClient_IgnoresProxyEnv(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	t.Setenv("https_proxy", "http://127.0.0.1:1")
	t.Setenv("ALL_PROXY", "http://127.0.0.1:1")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("direct-ok"))
	}))
	defer srv.Close()

	port := serverPort(t, srv)
	fakeTarget := net.JoinHostPort(testPublicIP, port)
	resolver := newStaticResolver(map[string][]string{
		"files.example.test": {testPublicIP},
	})
	dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
	client := NewSafeClientWithDeps(Config{}, resolver, dialer)

	resp, err := client.Fetch(context.Background(), "http://files.example.test:"+port+"/direct")
	if err != nil {
		t.Fatalf("Fetch failed with proxy env set: %v", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(body) != "direct-ok" {
		t.Fatalf("body = %q, want %q", string(body), "direct-ok")
	}
}

func TestSafeClient_NoAutoDecompression(t *testing.T) {
	plainPayload := "plain-uncompressed-payload"
	var gzipBuf bytes.Buffer
	gz := gzip.NewWriter(&gzipBuf)
	_, _ = gz.Write([]byte(plainPayload))
	_ = gz.Close()
	rawGzip := gzipBuf.Bytes()

	t.Run("identity header prevents gzip response", func(t *testing.T) {
		var seenAE string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenAE = r.Header.Get("Accept-Encoding")
			if strings.Contains(seenAE, "gzip") {
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write(rawGzip)
				return
			}
			_, _ = w.Write([]byte(plainPayload))
		}))
		defer srv.Close()

		port := serverPort(t, srv)
		fakeTarget := net.JoinHostPort(testPublicIP, port)
		resolver := newStaticResolver(map[string][]string{
			"files.example.test": {testPublicIP},
		})
		dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
		client := NewSafeClientWithDeps(Config{}, resolver, dialer)

		resp, err := client.Fetch(context.Background(), "http://files.example.test:"+port+"/data")
		if err != nil {
			t.Fatalf("Fetch failed: %v", err)
		}
		defer resp.Body.Close()

		if seenAE != "identity" {
			t.Fatalf("Accept-Encoding = %q, want %q", seenAE, "identity")
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if string(body) != plainPayload {
			t.Fatalf("body = %q, want %q", string(body), plainPayload)
		}
	})

	t.Run("forced gzip response is not auto-decompressed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(rawGzip)
		}))
		defer srv.Close()

		port := serverPort(t, srv)
		fakeTarget := net.JoinHostPort(testPublicIP, port)
		resolver := newStaticResolver(map[string][]string{
			"files.example.test": {testPublicIP},
		})
		dialer := newBridgeDialer(fakeTarget, srv.Listener.Addr().String())
		client := NewSafeClientWithDeps(Config{}, resolver, dialer)

		resp, err := client.Fetch(context.Background(), "http://files.example.test:"+port+"/forced-gzip")
		if err != nil {
			t.Fatalf("Fetch failed: %v", err)
		}
		defer resp.Body.Close()

		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		if !bytes.Equal(body, rawGzip) {
			t.Fatalf("expected raw gzip bytes (%d bytes), got %d bytes (%q)", len(rawGzip), len(body), string(body))
		}
		if resp.Header.Get("Content-Encoding") != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", resp.Header.Get("Content-Encoding"))
		}
	})
}
