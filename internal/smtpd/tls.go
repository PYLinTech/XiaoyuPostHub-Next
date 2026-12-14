package smtpd

import (
	"crypto/tls"
	"fmt"
	"log"
	"os"
	"sync"
	"time"
)

const certReloadCheckInterval = 5 * time.Second

type certFileStamp struct {
	modTime time.Time
	size    int64
}

// CertReloader 按证书与私钥文件状态缓存并在续签更新时自动热重载 TLS 证书，无需重启 SMTP 监听。
type CertReloader struct {
	certPath string
	keyPath  string

	mu        sync.RWMutex
	cert      *tls.Certificate
	certStamp certFileStamp
	keyStamp  certFileStamp
	checkedAt time.Time
}

// NewCertReloader 预加载证书并构造支持热重载的 *tls.Config（供 STARTTLS 使用）。
func NewCertReloader(certPath, keyPath string) (*CertReloader, *tls.Config, error) {
	if certPath == "" || keyPath == "" {
		return nil, nil, fmt.Errorf("smtpd: certPath and keyPath are required")
	}
	r := &CertReloader{certPath: certPath, keyPath: keyPath}
	if err := r.reloadLocked(); err != nil {
		return nil, nil, err
	}
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return r.getCertificate(), nil
		},
	}
	return r, cfg, nil
}

func statStamp(path string) (certFileStamp, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return certFileStamp{}, err
	}
	return certFileStamp{modTime: fi.ModTime(), size: fi.Size()}, nil
}

func (r *CertReloader) reloadLocked() error {
	cs, err := statStamp(r.certPath)
	if err != nil {
		return fmt.Errorf("smtpd: stat cert %s: %w", r.certPath, err)
	}
	ks, err := statStamp(r.keyPath)
	if err != nil {
		return fmt.Errorf("smtpd: stat key %s: %w", r.keyPath, err)
	}
	pair, err := tls.LoadX509KeyPair(r.certPath, r.keyPath)
	if err != nil {
		return fmt.Errorf("smtpd: load keypair (%s, %s): %w", r.certPath, r.keyPath, err)
	}
	r.cert = &pair
	r.certStamp = cs
	r.keyStamp = ks
	r.checkedAt = time.Now()
	return nil
}

func (r *CertReloader) getCertificate() *tls.Certificate {
	now := time.Now()
	r.mu.RLock()
	cached := r.cert
	recentlyChecked := now.Sub(r.checkedAt) < certReloadCheckInterval
	r.mu.RUnlock()
	if recentlyChecked {
		return cached
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if now.Sub(r.checkedAt) < certReloadCheckInterval {
		return r.cert
	}
	r.checkedAt = now
	cs, cerr := statStamp(r.certPath)
	ks, kerr := statStamp(r.keyPath)
	if cerr != nil || kerr != nil {
		return r.cert
	}
	if cs == r.certStamp && ks == r.keyStamp {
		return r.cert
	}
	pair, err := tls.LoadX509KeyPair(r.certPath, r.keyPath)
	if err != nil {
		log.Printf("[WARN] SMTP TLS 证书热重载失败（沿用旧证书）: %v", err)
		return r.cert
	}
	r.cert = &pair
	r.certStamp = cs
	r.keyStamp = ks
	log.Printf("[INFO] SMTP STARTTLS 证书已热重载: %s", r.certPath)
	return r.cert
}
