package safenet

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

const (
	maxURLLength      = 2048
	maxHostnameLength = 253
	maxLabelLength    = 63
)

var (
	// ErrInvalidURL indicates a syntactically invalid or disallowed URL structure.
	ErrInvalidURL = errors.New("safenet: invalid url")
	// ErrBlockedHost indicates a host or port disallowed by SSRF policy.
	ErrBlockedHost = errors.New("safenet: blocked host")
	// ErrBlockedIP indicates an IP address disallowed by SSRF policy.
	ErrBlockedIP = errors.New("safenet: blocked ip")
	// ErrTooManyRedirects indicates the redirect chain exceeded MaxRedirects.
	ErrTooManyRedirects = errors.New("safenet: too many redirects")
	// ErrProtocolDowngrade indicates an https-to-http redirect downgrade.
	ErrProtocolDowngrade = errors.New("safenet: protocol downgrade")
	// ErrInvalidRedirect indicates a redirect target failed validation.
	ErrInvalidRedirect = errors.New("safenet: invalid redirect")
)

var blockedExactHosts = map[string]struct{}{
	"localhost":                {},
	"local":                    {},
	"internal":                 {},
	"localdomain":              {},
	"home.arpa":                {},
	"metadata.google.internal": {},
	"metadata.goog":            {},
	"instance-data":            {},
}

var blockedHostSuffixes = []string{
	".localhost",
	".local",
	".internal",
	".localdomain",
	".home.arpa",
	".metadata.goog",
	".instance-data",
}

var blockedPrefixes = []netip.Prefix{
	// IPv4 reserved, private, link-local, CGNAT, documentation, multicast, broadcast.
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("255.255.255.255/32"),

	// IPv6 unspecified, loopback, translation, NAT64, documentation, ULA, link/site-local, multicast.
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("::ffff:0:0/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:2::/48"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2001:10::/28"),
	netip.MustParsePrefix("2001:20::/28"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

// ValidateURL validates raw against SSRF policy and returns a normalized URL copy.
func ValidateURL(raw string) (*url.URL, error) {
	if raw == "" || len(raw) > maxURLLength {
		return nil, fmt.Errorf("%w: invalid length", ErrInvalidURL)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return nil, fmt.Errorf("%w: contains whitespace or control character", ErrInvalidURL)
		}
	}

	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: parse failed", ErrInvalidURL)
	}
	if u.Opaque != "" {
		return nil, fmt.Errorf("%w: opaque url not allowed", ErrInvalidURL)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme", ErrInvalidURL)
	}

	if u.User != nil {
		return nil, fmt.Errorf("%w: userinfo not allowed", ErrInvalidURL)
	}

	rawHost := u.Hostname()
	host := strings.TrimSuffix(strings.ToLower(rawHost), ".")
	if host == "" {
		return nil, fmt.Errorf("%w: empty hostname", ErrInvalidURL)
	}
	if len(host) > maxHostnameLength {
		return nil, fmt.Errorf("%w: hostname too long", ErrInvalidURL)
	}
	for i := 0; i < len(host); i++ {
		b := host[i]
		if b >= 0x80 {
			return nil, fmt.Errorf("%w: non-ascii hostname", ErrInvalidURL)
		}
		if b <= 0x20 || b == 0x7f {
			return nil, fmt.Errorf("%w: invalid hostname character", ErrInvalidURL)
		}
		if b == '%' {
			return nil, fmt.Errorf("%w: zone or percent not allowed in hostname", ErrInvalidURL)
		}
	}

	bracketed := strings.HasPrefix(u.Host, "[")
	if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
		if bracketed && !addr.Is6() {
			return nil, fmt.Errorf("%w: invalid bracketed host", ErrInvalidURL)
		}
		if addr.Zone() != "" {
			return nil, fmt.Errorf("%w: zone not allowed", ErrBlockedIP)
		}
		if err := CheckIP(addr); err != nil {
			return nil, err
		}
		host = addr.String()
	} else {
		if bracketed {
			return nil, fmt.Errorf("%w: invalid bracketed host", ErrInvalidURL)
		}
		if isBlockedHostname(host) {
			return nil, fmt.Errorf("%w: disallowed hostname", ErrBlockedHost)
		}
		if isNonCanonicalIPEncoding(host) {
			return nil, fmt.Errorf("%w: non-canonical ip encoding", ErrBlockedHost)
		}
		if !strings.Contains(host, ".") {
			return nil, fmt.Errorf("%w: single-label hostname not allowed", ErrBlockedHost)
		}
		if err := validateDomainLabels(host); err != nil {
			return nil, err
		}
	}

	port := u.Port()
	if port != "" {
		if err := validatePort(port); err != nil {
			return nil, err
		}
	}

	out := *u
	out.Scheme = scheme
	out.User = nil
	out.Fragment = ""
	out.RawFragment = ""
	out.Host = formatHostPort(host, port)
	return &out, nil
}

// CheckIP verifies that addr is a globally routable public unicast IP address.
func CheckIP(addr netip.Addr) error {
	if !addr.IsValid() {
		return fmt.Errorf("%w: invalid address", ErrBlockedIP)
	}
	if addr.Zone() != "" {
		return fmt.Errorf("%w: zone not allowed", ErrBlockedIP)
	}

	addr = addr.Unmap()

	if !addr.IsGlobalUnicast() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsUnspecified() {
		return fmt.Errorf("%w: non-public address", ErrBlockedIP)
	}

	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return fmt.Errorf("%w: blocked address range", ErrBlockedIP)
		}
	}

	return nil
}

func isBlockedHostname(host string) bool {
	if _, ok := blockedExactHosts[host]; ok {
		return true
	}
	for _, suffix := range blockedHostSuffixes {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

func isNonCanonicalIPEncoding(host string) bool {
	labels := strings.Split(host, ".")
	if len(labels) == 0 {
		return false
	}
	for _, label := range labels {
		if !isNumericOrHexLabel(label) {
			return false
		}
	}
	return true
}

func isNumericOrHexLabel(label string) bool {
	if label == "" {
		return false
	}
	if len(label) > 2 && label[0] == '0' && (label[1] == 'x' || label[1] == 'X') {
		for i := 2; i < len(label); i++ {
			c := label[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
		return true
	}
	for i := 0; i < len(label); i++ {
		if label[i] < '0' || label[i] > '9' {
			return false
		}
	}
	return true
}

func validateDomainLabels(host string) error {
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if label == "" || len(label) > maxLabelLength {
			return fmt.Errorf("%w: invalid hostname label", ErrInvalidURL)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("%w: invalid hostname label", ErrInvalidURL)
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
				return fmt.Errorf("%w: invalid hostname character", ErrInvalidURL)
			}
		}
	}
	return nil
}

func validatePort(portStr string) error {
	if portStr == "" {
		return nil
	}
	for i := 0; i < len(portStr); i++ {
		if portStr[i] < '0' || portStr[i] > '9' {
			return fmt.Errorf("%w: invalid port", ErrBlockedHost)
		}
	}
	port, err := strconv.ParseUint(portStr, 10, 64)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("%w: port out of range", ErrBlockedHost)
	}
	if port == 80 || port == 443 || (port >= 1024 && port <= 65535) {
		return nil
	}
	return fmt.Errorf("%w: port not allowed", ErrBlockedHost)
}

func formatHostPort(host, port string) string {
	if port != "" {
		return net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}
