package smtpd

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeTestCertFiles(t *testing.T, dir, cn string, serial int64) (string, string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{cn},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

func startTLSHandshakePeerSerial(t *testing.T, addr string) *big.Int {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	r := bufio.NewReader(conn)
	if line, err := r.ReadString('\n'); err != nil || !strings.HasPrefix(line, "220") {
		t.Fatalf("banner = %q, err = %v", line, err)
	}
	_, _ = conn.Write([]byte("EHLO tls.test\r\n"))
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if len(line) >= 4 && line[3] == ' ' {
			break
		}
	}
	_, _ = conn.Write([]byte("STARTTLS\r\n"))
	if line, err := r.ReadString('\n'); err != nil || !strings.HasPrefix(line, "220") {
		t.Fatalf("STARTTLS reply = %q, err = %v", line, err)
	}
	tc := tls.Client(conn, &tls.Config{InsecureSkipVerify: true})
	if err := tc.Handshake(); err != nil {
		t.Fatal(err)
	}
	state := tc.ConnectionState()
	_, _ = tc.Write([]byte("QUIT\r\n"))
	return state.PeerCertificates[0].SerialNumber
}

func TestCertReloaderHotReloadAndFallback(t *testing.T) {
	dir := t.TempDir()
	certPath, keyPath := writeTestCertFiles(t, dir, "ph.pylin.cn", 101)
	reloader, tlsCfg, err := NewCertReloader(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	rcv := &fakeReceiver{}
	srv, addr := startServer(t, Config{Receiver: rcv, Hostname: "ph.pylin.cn", TLSConfig: tlsCfg})
	defer srv.Shutdown(context.Background())

	if serial := startTLSHandshakePeerSerial(t, addr); serial.Int64() != 101 {
		t.Fatalf("initial serial = %d, want 101", serial.Int64())
	}

	// 写入新证书并推动检查时间戳，应在不重启服务的情况下热加载新证书
	writeTestCertFiles(t, dir, "ph.pylin.cn", 202)
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(certPath, future, future)
	_ = os.Chtimes(keyPath, future, future)
	reloader.mu.Lock()
	reloader.checkedAt = time.Time{}
	reloader.mu.Unlock()

	if serial := startTLSHandshakePeerSerial(t, addr); serial.Int64() != 202 {
		t.Fatalf("reloaded serial = %d, want 202", serial.Int64())
	}

	// 若续签中途写坏了文件，应继续沿用旧证书 202 而不中断 TLS 握手
	_ = os.WriteFile(keyPath, []byte("broken key"), 0o600)
	future2 := time.Now().Add(4 * time.Second)
	_ = os.Chtimes(keyPath, future2, future2)
	reloader.mu.Lock()
	reloader.checkedAt = time.Time{}
	reloader.mu.Unlock()

	if serial := startTLSHandshakePeerSerial(t, addr); serial.Int64() != 202 {
		t.Fatalf("fallback serial = %d, want 202", serial.Int64())
	}
}
