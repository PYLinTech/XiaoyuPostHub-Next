// Package auth 提供密码哈希、随机令牌、API Key 作用域与登录防爆破限流能力。
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

const (
	bcryptCost        = 10
	MinPasswordLength = 8
	APIKeyPrefix      = "xphk_"
	LegacyAPIKeyPfx   = "xph_"
)

// IsAPIKeyToken 判断给定令牌是否为 v2 (xphk_) 或历史 v1 (xph_) API Key。
func IsAPIKeyToken(token string) bool {
	return strings.HasPrefix(token, APIKeyPrefix) || strings.HasPrefix(token, LegacyAPIKeyPfx)
}

var (
	ErrWeakPassword = errors.New("auth: 密码长度需为 8~72 个字符")
	ErrBadScope     = errors.New("auth: 非法的 API Key 作用域")
)

var b32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// HashPassword 对明文密码执行 bcrypt 哈希。
func HashPassword(plain string) (string, error) {
	if utf8.RuneCountInString(plain) < MinPasswordLength || len(plain) > 72 {
		return "", ErrWeakPassword
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(plain), bcryptCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// HashSharePassword 对分享访问密码执行 bcrypt 哈希（允许 4 位及以上的短访问口令）。
func HashSharePassword(plain string) (string, error) {
	if len(plain) < 4 || len(plain) > 72 {
		return "", fmt.Errorf("%w: 分享密码长度需为 4~72 个字符", ErrWeakPassword)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(plain), bcryptCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// VerifyPassword 校验明文密码是否匹配哈希（同时兼容 v2 bcrypt 与 v1 argon2id 历史账号哈希）。
func VerifyPassword(hash, plain string) bool {
	if hash == "" || plain == "" {
		return false
	}
	if strings.HasPrefix(hash, "$argon2id$") {
		return verifyArgon2id(hash, plain)
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(plain)) == nil
}

func verifyArgon2id(encoded, plain string) bool {
	parts := strings.Split(strings.TrimSpace(encoded), "$")
	if len(parts) != 6 || parts[1] != "argon2id" || parts[2] != fmt.Sprintf("v=%d", argon2.Version) {
		return false
	}
	var memory, iter uint32
	var threads uint8
	for _, kv := range strings.Split(parts[3], ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return false
		}
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil {
			return false
		}
		switch k {
		case "m":
			memory = uint32(n)
		case "t":
			iter = uint32(n)
		case "p":
			if n > 32 {
				return false
			}
			threads = uint8(n)
		default:
			return false
		}
	}
	if memory == 0 || memory > 512*1024 || iter == 0 || iter > 32 || threads == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 || len(salt) > 64 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 || len(want) > 64 {
		return false
	}
	got := argon2.IDKey([]byte(plain), salt, iter, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// GenerateOpaqueToken 生成随机令牌及对应的 SHA-256 哈希。
func GenerateOpaqueToken(byteLen int) (raw, hash string, err error) {
	if byteLen <= 0 {
		byteLen = 32
	}
	buf := make([]byte, byteLen)
	if _, err = rand.Read(buf); err != nil {
		return "", "", err
	}
	raw = b32.EncodeToString(buf)
	return raw, HashToken(raw), nil
}

// GenerateAPIKey 生成带 xphk_ 前缀的 API Key、展示前缀与 SHA-256 哈希。
func GenerateAPIKey() (raw, prefix, hash string, err error) {
	rnd, _, err := GenerateOpaqueToken(24)
	if err != nil {
		return "", "", "", err
	}
	raw = APIKeyPrefix + rnd
	prefix = raw
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	return raw, prefix, HashToken(raw), nil
}

// HashToken 返回令牌的 SHA-256 十六进制摘要（用于会话与 API Key 落库）。
func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

// Scope 标识 API Key 可调用的能力域。
type Scope string

const (
	ScopeFSRead       Scope = "fs:read"
	ScopeFSWrite      Scope = "fs:write"
	ScopeDeliveryPlan Scope = "delivery:plan"
	ScopeShareWrite   Scope = "share:write"
	ScopeDirectWrite  Scope = "direct_link:write"
	ScopeMailRead     Scope = "mail:read"
	ScopeMailWrite    Scope = "mail:write"
)

var validScopes = map[Scope]struct{}{
	ScopeFSRead:       {},
	ScopeFSWrite:      {},
	ScopeDeliveryPlan: {},
	ScopeShareWrite:   {},
	ScopeDirectWrite:  {},
	ScopeMailRead:     {},
	ScopeMailWrite:    {},
}

// NormalizeScopes 校验并规范化逗号分隔的 Scope 列表。
func NormalizeScopes(scopes []string) (string, error) {
	if len(scopes) == 0 {
		return "", nil
	}
	seen := make(map[Scope]struct{}, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		s := Scope(strings.TrimSpace(raw))
		if s == "" {
			return "", fmt.Errorf("%w: 作用域不能为空", ErrBadScope)
		}
		if _, ok := validScopes[s]; !ok {
			return "", fmt.Errorf("%w: %s", ErrBadScope, s)
		}
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			out = append(out, string(s))
		}
	}
	return strings.Join(out, ","), nil
}

// HasScope 判断持久化作用域串是否包含目标 Scope。
func HasScope(storedCSV string, target Scope) bool {
	if strings.TrimSpace(storedCSV) == "" {
		return true
	}
	for _, item := range strings.Split(storedCSV, ",") {
		if Scope(strings.TrimSpace(item)) == target {
			return true
		}
	}
	return false
}

const (
	throttleMaxEntries  = 16384
	throttleDecayWindow = 30 * time.Minute
)

type failEntry struct {
	count      int
	lastFail   time.Time
	blockedTil time.Time
}

// LoginThrottle 实现账号与 IP 维度的指数退避防爆破限制器。
type LoginThrottle struct {
	mu      sync.Mutex
	entries map[string]failEntry
	maxWait time.Duration
}

func NewLoginThrottle(maxWait time.Duration) *LoginThrottle {
	if maxWait <= 0 {
		maxWait = 30 * time.Second
	}
	return &LoginThrottle{
		entries: make(map[string]failEntry),
		maxWait: maxWait,
	}
}

func (t *LoginThrottle) evictIfNeededLocked(now time.Time) {
	for k, e := range t.entries {
		if now.Sub(e.lastFail) > throttleDecayWindow && now.After(e.blockedTil) {
			delete(t.entries, k)
		}
	}
	for len(t.entries) >= throttleMaxEntries {
		var oldestKey string
		var oldestTime time.Time
		first := true
		for k, e := range t.entries {
			if first || e.lastFail.Before(oldestTime) {
				oldestKey = k
				oldestTime = e.lastFail
				first = false
			}
		}
		if oldestKey == "" {
			break
		}
		delete(t.entries, oldestKey)
	}
}

// Check 返回距离下次允许尝试的剩余等待时间（0 表示放行）。
func (t *LoginThrottle) Check(key string, now time.Time) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entries[key]
	if !ok {
		return 0
	}
	if now.Sub(e.lastFail) > throttleDecayWindow && !now.Before(e.blockedTil) {
		delete(t.entries, key)
		return 0
	}
	if now.Before(e.blockedTil) {
		return e.blockedTil.Sub(now)
	}
	return 0
}

// RecordFailure 记录一次认证失败并计算退避窗口。
func (t *LoginThrottle) RecordFailure(key string, now time.Time) time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, exists := t.entries[key]
	if exists && now.Sub(e.lastFail) > throttleDecayWindow && !now.Before(e.blockedTil) {
		e = failEntry{}
		exists = false
	}
	if !exists && len(t.entries) >= throttleMaxEntries {
		t.evictIfNeededLocked(now)
	}
	e.count++
	e.lastFail = now
	wait := time.Duration(0)
	if e.count >= 3 {
		shift := e.count - 3
		if shift > 6 {
			shift = 6
		}
		wait = time.Second << shift
		if wait > t.maxWait {
			wait = t.maxWait
		}
		e.blockedTil = now.Add(wait)
	}
	t.entries[key] = e
	return wait
}

// Reset 在登录成功后清理失败计数。
func (t *LoginThrottle) Reset(key string) {
	t.mu.Lock()
	delete(t.entries, key)
	t.mu.Unlock()
}

// SetMaxWait 动态调整最大登录退避时间。
func (t *LoginThrottle) SetMaxWait(d time.Duration) {
	if d <= 0 {
		d = 30 * time.Second
	}
	t.mu.Lock()
	t.maxWait = d
	t.mu.Unlock()
}
