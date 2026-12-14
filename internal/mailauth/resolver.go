// Package mailauth 提供纯 Go 的入站邮件认证能力：RFC 6376 DKIM 验签与 RFC 7489 DMARC 对齐判定。
package mailauth

import (
	"context"
	"errors"
	"net"
	"time"
)

const defaultDNSTimeout = 10 * time.Second

// ErrNXDOMAIN 表示目标 DNS 域名确定不存在。
var ErrNXDOMAIN = errors.New("mailauth: NXDOMAIN")

// TXTResolver 抽象 DMARC/DKIM 所需的 DNS TXT 查询能力，便于单测注入。
type TXTResolver interface {
	LookupTXT(ctx context.Context, domain string) ([]string, error)
}

type netTXTResolver struct{}

func (netTXTResolver) LookupTXT(ctx context.Context, domain string) ([]string, error) {
	qCtx := ctx
	var cancel context.CancelFunc
	if _, ok := ctx.Deadline(); !ok {
		qCtx, cancel = context.WithTimeout(ctx, defaultDNSTimeout)
		defer cancel()
	}
	txts, err := net.DefaultResolver.LookupTXT(qCtx, domain)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return nil, ErrNXDOMAIN
		}
		return nil, err
	}
	return txts, nil
}

func defaultResolver(r TXTResolver) TXTResolver {
	if r != nil {
		return r
	}
	return netTXTResolver{}
}
