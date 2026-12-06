package store

import (
	"crypto/rand"
	"encoding/base32"
	"strings"
)

var idEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// NewID 生成带前缀的随机可读标识（用于存储池、上传、分享、票据、邮件等）。
func NewID(prefix string) string {
	var buf [12]byte
	_, _ = rand.Read(buf[:])
	raw := strings.ToLower(idEncoding.EncodeToString(buf[:]))
	if prefix == "" {
		return raw
	}
	return prefix + raw
}
