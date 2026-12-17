package safenet

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	defaultUserAgent              = "XiaoyuPostHub-CloudDownload/1.0"
	defaultMaxRedirects           = 5
	defaultDNSLookupTimeout       = 10 * time.Second
	defaultDialTimeout            = 15 * time.Second
	defaultTLSHandshakeTimeout    = 15 * time.Second
	defaultResponseHeaderTimeout  = 30 * time.Second
	defaultMaxResponseHeaderBytes = int64(64 << 10)
)

// Resolver resolves hostnames to IP addresses.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// RawDialer establishes raw network connections.
type RawDialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Fetcher fetches a URL safely under SSRF controls.
type Fetcher interface {
	Fetch(ctx context.Context, rawURL string) (*http.Response, error)
}

// Config configures SafeClient timeouts, limits, and test-only TLS trust roots.
type Config struct {
	UserAgent              string
	MaxRedirects           int
	DNSLookupTimeout       time.Duration
	DialTimeout            time.Duration
	TLSHandshakeTimeout    time.Duration
	ResponseHeaderTimeout  time.Duration
	MaxResponseHeaderBytes int64
	TLSRootCAs             *x509.CertPool
}

// SafeClient performs HTTP(S) GET requests with strict SSRF protection.
type SafeClient struct {
	cfg      Config
	resolver Resolver
	dialer   RawDialer
	client   *http.Client
}

var _ Fetcher = (*SafeClient)(nil)

// NewSafeClient constructs a production SafeClient with hardcoded SSRF policy
// and system TLS roots.
func NewSafeClient(cfg Config) *SafeClient {
	cfg.TLSRootCAs = nil
	return NewSafeClientWithDeps(cfg, nil, nil)
}

// NewSafeClientWithDeps constructs a SafeClient with injected Resolver, RawDialer,
// and optional custom TLSRootCAs (intended for deterministic offline tests).
func NewSafeClientWithDeps(cfg Config, resolver Resolver, dialer RawDialer) *SafeClient {
	cfg = normalizeConfig(cfg)
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	if dialer == nil {
		dialer = &net.Dialer{
			Timeout:   cfg.DialTimeout,
			KeepAlive: -1,
		}
	}

	sc := &SafeClient{
		cfg:      cfg,
		resolver: resolver,
		dialer:   dialer,
	}

	transport := &http.Transport{
		Proxy:                  nil,
		DialContext:            sc.safeDialContext,
		DisableCompression:     true,
		DisableKeepAlives:      true,
		ForceAttemptHTTP2:      false,
		TLSHandshakeTimeout:    cfg.TLSHandshakeTimeout,
		ResponseHeaderTimeout:  cfg.ResponseHeaderTimeout,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: cfg.MaxResponseHeaderBytes,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    cfg.TLSRootCAs,
		},
	}

	sc.client = &http.Client{
		Transport:     transport,
		Jar:           nil,
		Timeout:       0,
		CheckRedirect: sc.checkRedirect,
	}

	return sc
}

// Fetch validates rawURL and executes a safe HTTP(S) GET request.
func (c *SafeClient) Fetch(ctx context.Context, rawURL string) (*http.Response, error) {
	u, err := ValidateURL(rawURL)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to create request", ErrInvalidURL)
	}
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Encoding", "identity")

	resp, err := c.client.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, err
	}
	return resp, nil
}

func (c *SafeClient) safeDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid target address", ErrInvalidURL)
	}
	if err := validatePort(port); err != nil {
		return nil, err
	}

	if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
		if err := CheckIP(addr); err != nil {
			return nil, err
		}
		return c.dialPinned(ctx, network, addr.Unmap(), port)
	}

	lookupCtx, cancel := context.WithTimeout(ctx, c.cfg.DNSLookupTimeout)
	defer cancel()

	ips, err := c.resolver.LookupNetIP(lookupCtx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("safenet: dns lookup failed: %w", err)
	}
	if len(ips) == 0 {
		return nil, errors.New("safenet: dns lookup returned no addresses")
	}

	unique := make([]netip.Addr, 0, len(ips))
	seen := make(map[netip.Addr]struct{}, len(ips))
	for _, ip := range ips {
		if err := CheckIP(ip); err != nil {
			return nil, err
		}
		unmapped := ip.Unmap()
		if _, exists := seen[unmapped]; exists {
			continue
		}
		seen[unmapped] = struct{}{}
		unique = append(unique, unmapped)
	}

	var lastErr error
	for _, ip := range unique {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		conn, dialErr := c.dialPinned(ctx, network, ip, port)
		if dialErr == nil {
			return conn, nil
		}
		if errors.Is(dialErr, ErrBlockedIP) {
			return nil, dialErr
		}
		lastErr = dialErr
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("safenet: dial failed")
}

func (c *SafeClient) dialPinned(ctx context.Context, network string, ip netip.Addr, port string) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, c.cfg.DialTimeout)
	defer cancel()

	target := net.JoinHostPort(ip.String(), port)
	conn, err := c.dialer.DialContext(dialCtx, network, target)
	if err != nil {
		return nil, err
	}

	if err := checkRemoteAddr(conn.RemoteAddr()); err != nil {
		_ = conn.Close()
		return nil, err
	}

	return conn, nil
}

func checkRemoteAddr(ra net.Addr) error {
	if ra == nil {
		return fmt.Errorf("%w: missing remote address", ErrBlockedIP)
	}

	switch a := ra.(type) {
	case *net.TCPAddr:
		if a.Zone != "" {
			return fmt.Errorf("%w: zone not allowed", ErrBlockedIP)
		}
		addr, ok := netip.AddrFromSlice(a.IP)
		if !ok {
			return fmt.Errorf("%w: invalid remote address", ErrBlockedIP)
		}
		return CheckIP(addr)
	case *net.UDPAddr:
		if a.Zone != "" {
			return fmt.Errorf("%w: zone not allowed", ErrBlockedIP)
		}
		addr, ok := netip.AddrFromSlice(a.IP)
		if !ok {
			return fmt.Errorf("%w: invalid remote address", ErrBlockedIP)
		}
		return CheckIP(addr)
	default:
		rHost, _, err := net.SplitHostPort(ra.String())
		if err != nil {
			return fmt.Errorf("%w: invalid remote address", ErrBlockedIP)
		}
		addr, err := netip.ParseAddr(rHost)
		if err != nil {
			return fmt.Errorf("%w: invalid remote address", ErrBlockedIP)
		}
		return CheckIP(addr)
	}
}

func (c *SafeClient) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > c.cfg.MaxRedirects {
		return fmt.Errorf("%w: redirect limit exceeded", ErrTooManyRedirects)
	}
	if req.URL == nil {
		return fmt.Errorf("%w: %w", ErrInvalidRedirect, ErrInvalidURL)
	}

	normalized, err := ValidateURL(req.URL.String())
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRedirect, err)
	}

	if len(via) > 0 && via[len(via)-1].URL != nil {
		prevScheme := strings.ToLower(via[len(via)-1].URL.Scheme)
		if prevScheme == "https" && normalized.Scheme == "http" {
			return fmt.Errorf("%w: https to http redirect blocked", ErrProtocolDowngrade)
		}
	}

	*req.URL = *normalized
	req.Host = ""

	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	req.Header.Del("Proxy-Authorization")
	req.Header.Del("Referer")
	req.Header.Set("User-Agent", c.cfg.UserAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Encoding", "identity")

	return nil
}

// RedactURL returns a log-safe URL retaining only scheme://hostname[:port]/path,
// lowercasing host, stripping userinfo and fragment, and replacing non-empty queries
// with ?<redacted>. Returns empty string if parsing fails.
func RedactURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return ""
	}

	var b strings.Builder
	b.WriteString(strings.ToLower(u.Scheme))
	b.WriteString("://")
	b.WriteString(formatHostPort(host, u.Port()))
	b.WriteString(u.EscapedPath())
	if u.RawQuery != "" {
		b.WriteString("?<redacted>")
	}
	return b.String()
}

func normalizeConfig(cfg Config) Config {
	if cfg.UserAgent == "" {
		cfg.UserAgent = defaultUserAgent
	}
	if cfg.MaxRedirects <= 0 {
		cfg.MaxRedirects = defaultMaxRedirects
	}
	if cfg.DNSLookupTimeout <= 0 {
		cfg.DNSLookupTimeout = defaultDNSLookupTimeout
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = defaultDialTimeout
	}
	if cfg.TLSHandshakeTimeout <= 0 {
		cfg.TLSHandshakeTimeout = defaultTLSHandshakeTimeout
	}
	if cfg.ResponseHeaderTimeout <= 0 {
		cfg.ResponseHeaderTimeout = defaultResponseHeaderTimeout
	}
	if cfg.MaxResponseHeaderBytes <= 0 {
		cfg.MaxResponseHeaderBytes = defaultMaxResponseHeaderBytes
	}
	return cfg
}
