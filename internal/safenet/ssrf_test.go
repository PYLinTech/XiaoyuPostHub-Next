package safenet

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestValidateURL(t *testing.T) {
	exactMaxURL := "https://files.example.test/" + strings.Repeat("a", maxURLLength-len("https://files.example.test/"))
	overMaxURL := exactMaxURL + "b"

	// 4 labels of 62 + 3 dots = 251; add 2 chars -> 253.
	exactMaxHost := strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)
	if len(exactMaxHost) != maxHostnameLength {
		t.Fatalf("test setup bug: exactMaxHost len = %d, want %d", len(exactMaxHost), maxHostnameLength)
	}
	overMaxHost := exactMaxHost + "e"

	tests := []struct {
		name     string
		raw      string
		wantErr  error
		wantNorm string
	}{
		// Allowed cases
		{
			name:     "http domain",
			raw:      "http://files.example.test/path/to/file.bin",
			wantNorm: "http://files.example.test/path/to/file.bin",
		},
		{
			name:     "https domain normalized",
			raw:      "HTTPS://Files.Example.TEST./dl/file.zip?x=1#section",
			wantNorm: "https://files.example.test/dl/file.zip?x=1",
		},
		{
			name:     "explicit port 80",
			raw:      "http://files.example.test:80/a",
			wantNorm: "http://files.example.test:80/a",
		},
		{
			name:     "explicit port 443",
			raw:      "https://files.example.test:443/a",
			wantNorm: "https://files.example.test:443/a",
		},
		{
			name:     "explicit port 1024",
			raw:      "http://files.example.test:1024/a",
			wantNorm: "http://files.example.test:1024/a",
		},
		{
			name:     "explicit port 8080",
			raw:      "http://files.example.test:8080/a",
			wantNorm: "http://files.example.test:8080/a",
		},
		{
			name:     "explicit port 65535",
			raw:      "https://files.example.test:65535/a",
			wantNorm: "https://files.example.test:65535/a",
		},
		{
			name:     "public ipv4 literal",
			raw:      "http://93.184.216.34/index.html",
			wantNorm: "http://93.184.216.34/index.html",
		},
		{
			name:     "public ipv4 literal with port",
			raw:      "https://1.1.1.1:443/dns",
			wantNorm: "https://1.1.1.1:443/dns",
		},
		{
			name:     "public ipv6 literal",
			raw:      "https://[2606:4700:4700::1111]/file",
			wantNorm: "https://[2606:4700:4700::1111]/file",
		},
		{
			name:     "public ipv6 literal with port",
			raw:      "https://[2606:4700:4700::1111]:8443/file#frag",
			wantNorm: "https://[2606:4700:4700::1111]:8443/file",
		},
		{
			name:     "numeric prefix subdomain allowed",
			raw:      "https://123.example.test/file",
			wantNorm: "https://123.example.test/file",
		},
		{
			name:     "localhost as subdomain of public domain allowed",
			raw:      "https://localhost.example.test/file",
			wantNorm: "https://localhost.example.test/file",
		},
		{
			name:     "exact max url length 2048",
			raw:      exactMaxURL,
			wantNorm: exactMaxURL,
		},
		{
			name:     "exact max hostname length 253",
			raw:      "https://" + exactMaxHost + "/ok",
			wantNorm: "https://" + exactMaxHost + "/ok",
		},

		// ErrInvalidURL cases
		{
			name:    "empty string",
			raw:     "",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "leading whitespace",
			raw:     " https://files.example.test/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "trailing whitespace",
			raw:     "https://files.example.test/a ",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "internal space",
			raw:     "https://files.example.test/a b",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "control char newline",
			raw:     "https://files.example.test/a\nb",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "control char tab",
			raw:     "https://files.example.test/\ta",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "control char nul",
			raw:     "https://files.example.test/\x00a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "control char del 0x7f",
			raw:     "https://files.example.test/\x7fa",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "unicode nbsp",
			raw:     "https://files.example.test/\u00a0a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "url exceeds 2048 bytes",
			raw:     overMaxURL,
			wantErr: ErrInvalidURL,
		},
		{
			name:    "hostname exceeds 253 bytes",
			raw:     "https://" + overMaxHost + "/x",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "unsupported scheme ftp",
			raw:     "ftp://files.example.test/file.bin",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "unsupported scheme file",
			raw:     "file:///etc/passwd",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "unsupported scheme gopher",
			raw:     "gopher://files.example.test/1",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "opaque url",
			raw:     "http:files.example.test/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "userinfo user and pass",
			raw:     "https://user:pass@files.example.test/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "userinfo user only",
			raw:     "https://user@files.example.test/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "empty host",
			raw:     "https:///path",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "dot only host",
			raw:     "https://./path",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "non-ascii hostname",
			raw:     "https://测试.example.test/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "non-ascii latin hostname",
			raw:     "https://bücher.example.test/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "ipv6 zone percent rejected",
			raw:     "http://[fe80::1%25eth0]/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "public ipv6 with zone percent rejected",
			raw:     "http://[2606:4700:4700::1111%25eth0]/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "percent in hostname rejected",
			raw:     "http://foo%25bar.example.test/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "bracketed ipv4 rejected",
			raw:     "http://[93.184.216.34]/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "empty label double dot",
			raw:     "http://files..example.test/a",
			wantErr: ErrInvalidURL,
		},
		{
			name:    "leading dot hostname",
			raw:     "http://.example.test/a",
			wantErr: ErrInvalidURL,
		},

		// ErrBlockedHost cases
		{
			name:    "localhost exact",
			raw:     "http://localhost/a",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "localhost uppercase with trailing dot",
			raw:     "http://LOCALHOST./a",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "subdomain of localhost",
			raw:     "http://api.localhost/a",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "dot local",
			raw:     "http://printer.local/a",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "dot internal",
			raw:     "http://service.internal/a",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "dot localdomain",
			raw:     "http://host.localdomain/a",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "dot home.arpa",
			raw:     "http://nas.home.arpa/a",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "metadata.google.internal",
			raw:     "http://metadata.google.internal/computeMetadata/v1/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "metadata.goog",
			raw:     "http://metadata.goog/computeMetadata/v1/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "instance-data",
			raw:     "http://instance-data/latest/meta-data/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "single label intranet",
			raw:     "http://intranet/secret",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "single label router",
			raw:     "http://router/admin",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "non-canonical decimal ip",
			raw:     "http://2130706433/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "non-canonical hex ip",
			raw:     "http://0x7f.0.0.1/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "non-canonical hex ip single integer",
			raw:     "http://0x7f000001/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "non-canonical short ip",
			raw:     "http://127.1/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "non-canonical octal ip",
			raw:     "http://0177.0.0.1/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "blocked port 22",
			raw:     "http://files.example.test:22/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "blocked port 81",
			raw:     "http://files.example.test:81/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "blocked port 0",
			raw:     "http://files.example.test:0/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "blocked port 65536",
			raw:     "http://files.example.test:65536/",
			wantErr: ErrBlockedHost,
		},
		{
			name:    "blocked port 1023",
			raw:     "http://files.example.test:1023/",
			wantErr: ErrBlockedHost,
		},

		// ErrBlockedIP cases
		{
			name:    "loopback ipv4",
			raw:     "http://127.0.0.1/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "loopback ipv4 trailing dot",
			raw:     "http://127.0.0.1./",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "private 10/8",
			raw:     "http://10.0.0.1/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "private 172.16/12",
			raw:     "http://172.16.0.1/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "private 192.168/16",
			raw:     "http://192.168.1.1/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "metadata 169.254.169.254",
			raw:     "http://169.254.169.254/latest/meta-data/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "cgnat alibaba metadata 100.100.100.200",
			raw:     "http://100.100.100.200/latest/meta-data/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "unspecified 0.0.0.0",
			raw:     "http://0.0.0.0/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "loopback ipv6",
			raw:     "http://[::1]/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "ipv4-mapped loopback ipv6",
			raw:     "http://[::ffff:127.0.0.1]/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "aws ipv6 metadata fd00:ec2::254",
			raw:     "http://[fd00:ec2::254]/latest/meta-data/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "link-local ipv6",
			raw:     "http://[fe80::1]/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "doc ipv4 192.0.2.1",
			raw:     "http://192.0.2.1/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "doc ipv6 2001:db8::1",
			raw:     "http://[2001:db8::1]/",
			wantErr: ErrBlockedIP,
		},
		{
			name:    "multicast ipv4",
			raw:     "http://224.0.0.1/",
			wantErr: ErrBlockedIP,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u, err := ValidateURL(tc.raw)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("ValidateURL(%q) err = %v, want errors.Is(_, %v)", tc.raw, err, tc.wantErr)
				}
				if u != nil {
					t.Fatalf("ValidateURL(%q) returned non-nil URL %v on error", tc.raw, u)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateURL(%q) unexpected err = %v", tc.raw, err)
			}
			if u.String() != tc.wantNorm {
				t.Fatalf("ValidateURL(%q) = %q, want %q", tc.raw, u.String(), tc.wantNorm)
			}
			if u.Fragment != "" || u.RawFragment != "" {
				t.Fatalf("ValidateURL(%q) did not clear fragment: %q / %q", tc.raw, u.Fragment, u.RawFragment)
			}
		})
	}
}

func TestCheckIP(t *testing.T) {
	tests := []struct {
		name    string
		addr    netip.Addr
		allowed bool
	}{
		// Public allowed
		{name: "public 93.184.216.34", addr: netip.MustParseAddr("93.184.216.34"), allowed: true},
		{name: "public 1.1.1.1", addr: netip.MustParseAddr("1.1.1.1"), allowed: true},
		{name: "public ipv6 cloudflare", addr: netip.MustParseAddr("2606:4700:4700::1111"), allowed: true},
		{name: "public ipv4-mapped unmaps to public", addr: netip.MustParseAddr("::ffff:93.184.216.34"), allowed: true},

		// Invalid / zone
		{name: "invalid zero addr", addr: netip.Addr{}, allowed: false},
		{name: "public ipv6 with zone", addr: netip.MustParseAddr("2606:4700:4700::1111%eth0"), allowed: false},
		{name: "link-local ipv6 with zone", addr: netip.MustParseAddr("fe80::1%eth0"), allowed: false},

		// IPv4 blocked
		{name: "ipv4 0.0.0.0/8", addr: netip.MustParseAddr("0.0.0.0"), allowed: false},
		{name: "ipv4 0.1.2.3", addr: netip.MustParseAddr("0.1.2.3"), allowed: false},
		{name: "ipv4 10.0.0.0/8", addr: netip.MustParseAddr("10.0.0.1"), allowed: false},
		{name: "ipv4 cgnat 100.64.0.1", addr: netip.MustParseAddr("100.64.0.1"), allowed: false},
		{name: "ipv4 cgnat 100.100.100.200", addr: netip.MustParseAddr("100.100.100.200"), allowed: false},
		{name: "ipv4 loopback", addr: netip.MustParseAddr("127.0.0.1"), allowed: false},
		{name: "ipv4 link-local metadata", addr: netip.MustParseAddr("169.254.169.254"), allowed: false},
		{name: "ipv4 172.16.0.0/12", addr: netip.MustParseAddr("172.16.0.1"), allowed: false},
		{name: "ipv4 192.0.0.0/24", addr: netip.MustParseAddr("192.0.0.1"), allowed: false},
		{name: "ipv4 doc 192.0.2.0/24", addr: netip.MustParseAddr("192.0.2.1"), allowed: false},
		{name: "ipv4 6to4 192.88.99.0/24", addr: netip.MustParseAddr("192.88.99.1"), allowed: false},
		{name: "ipv4 192.168.0.0/16", addr: netip.MustParseAddr("192.168.1.1"), allowed: false},
		{name: "ipv4 bench 198.18.0.0/15", addr: netip.MustParseAddr("198.18.0.1"), allowed: false},
		{name: "ipv4 doc 198.51.100.0/24", addr: netip.MustParseAddr("198.51.100.1"), allowed: false},
		{name: "ipv4 doc 203.0.113.0/24", addr: netip.MustParseAddr("203.0.113.1"), allowed: false},
		{name: "ipv4 multicast 224.0.0.0/4", addr: netip.MustParseAddr("224.0.0.1"), allowed: false},
		{name: "ipv4 reserved 240.0.0.0/4", addr: netip.MustParseAddr("240.0.0.1"), allowed: false},
		{name: "ipv4 broadcast", addr: netip.MustParseAddr("255.255.255.255"), allowed: false},

		// IPv6 blocked
		{name: "ipv6 unspecified", addr: netip.MustParseAddr("::"), allowed: false},
		{name: "ipv6 loopback", addr: netip.MustParseAddr("::1"), allowed: false},
		{name: "ipv6 ::/96", addr: netip.MustParseAddr("::93.184.216.34"), allowed: false},
		{name: "ipv6 mapped loopback", addr: netip.MustParseAddr("::ffff:127.0.0.1"), allowed: false},
		{name: "ipv6 mapped metadata", addr: netip.MustParseAddr("::ffff:169.254.169.254"), allowed: false},
		{name: "ipv6 nat64 well-known", addr: netip.MustParseAddr("64:ff9b::93.184.216.34"), allowed: false},
		{name: "ipv6 nat64 local", addr: netip.MustParseAddr("64:ff9b:1::1"), allowed: false},
		{name: "ipv6 discard 100::/64", addr: netip.MustParseAddr("100::1"), allowed: false},
		{name: "ipv6 teredo 2001::/32", addr: netip.MustParseAddr("2001::1"), allowed: false},
		{name: "ipv6 bench 2001:2::/48", addr: netip.MustParseAddr("2001:2::1"), allowed: false},
		{name: "ipv6 doc 2001:db8::/32", addr: netip.MustParseAddr("2001:db8::1"), allowed: false},
		{name: "ipv6 orchid 2001:10::/28", addr: netip.MustParseAddr("2001:10::1"), allowed: false},
		{name: "ipv6 orchidv2 2001:20::/28", addr: netip.MustParseAddr("2001:20::1"), allowed: false},
		{name: "ipv6 6to4 2002::/16", addr: netip.MustParseAddr("2002:5db8:d822::1"), allowed: false},
		{name: "ipv6 ula fc00::/7", addr: netip.MustParseAddr("fc00::1"), allowed: false},
		{name: "ipv6 aws metadata fd00:ec2::254", addr: netip.MustParseAddr("fd00:ec2::254"), allowed: false},
		{name: "ipv6 link-local fe80::/10", addr: netip.MustParseAddr("fe80::1"), allowed: false},
		{name: "ipv6 site-local fec0::/10", addr: netip.MustParseAddr("fec0::1"), allowed: false},
		{name: "ipv6 multicast ff00::/8", addr: netip.MustParseAddr("ff02::1"), allowed: false},
		{name: "ipv6 interface-local multicast", addr: netip.MustParseAddr("ff01::1"), allowed: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckIP(tc.addr)
			if tc.allowed {
				if err != nil {
					t.Fatalf("CheckIP(%v) unexpected err = %v", tc.addr, err)
				}
				return
			}
			if !errors.Is(err, ErrBlockedIP) {
				t.Fatalf("CheckIP(%v) err = %v, want ErrBlockedIP", tc.addr, err)
			}
		})
	}
}

func TestRedactURL(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{
			name: "strips userinfo query fragment and lowercases host",
			raw:  "HTTPS://alice:s3cr3t@Files.Example.TEST:8443/dl/report.pdf?token=abc&sig=xyz#page=2",
			want: "https://files.example.test:8443/dl/report.pdf?<redacted>",
		},
		{
			name: "no query leaves no question mark",
			raw:  "http://user@Example.COM/a/b#frag",
			want: "http://example.com/a/b",
		},
		{
			name: "ipv6 with port and query",
			raw:  "https://u:p@[2606:4700:4700::1111]:8443/file?secret=1#top",
			want: "https://[2606:4700:4700::1111]:8443/file?<redacted>",
		},
		{
			name: "invalid url returns empty",
			raw:  "://bad-url",
			want: "",
		},
		{
			name: "empty string returns empty",
			raw:  "",
			want: "",
		},
		{
			name: "relative path returns empty",
			raw:  "/just/a/path?secret=1",
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactURL(tc.raw)
			if got != tc.want {
				t.Fatalf("RedactURL(%q) = %q, want %q", tc.raw, got, tc.want)
			}
			if strings.Contains(got, "s3cr3t") || strings.Contains(got, "alice") || strings.Contains(got, "token=abc") || strings.Contains(got, "page=2") {
				t.Fatalf("RedactURL(%q) leaked sensitive info: %q", tc.raw, got)
			}
		})
	}
}
