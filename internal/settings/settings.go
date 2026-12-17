// Package settings 管理运行期可热更新的系统配置，敏感项通过 secretbox 加密落库。
package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

type Key string

const (
	KeySiteName              Key = "site.name"
	KeySiteGuestDownload     Key = "site.guest_download"
	KeySiteGuestPreview      Key = "site.guest_preview"
	KeySiteSystemMode        Key = "site.system_mode"
	KeySiteDirectLinkEnabled Key = "site.direct_link_enabled"
	KeySiteAPIEnabled        Key = "site.api_enabled"

	KeyCORSMainEnabled Key = "cors.main_enabled"
	KeyCORSMainOrigins Key = "cors.main_origins"
	KeyCORSSDKEnabled  Key = "cors.sdk_enabled"
	KeyCORSSDKOrigins  Key = "cors.sdk_origins"

	KeyShareMarkdownMaxChars Key = "share.markdown_max_chars"
	KeySharePickupTTL        Key = "share.pickup_ttl"

	KeyAuthRegisterMode   Key = "auth.register_mode"
	KeyAuthSessionTTL     Key = "auth.session_ttl"
	KeyAuthTrustedProxies Key = "auth.trusted_proxies"
	KeyAuthMaxFailDelay   Key = "auth.max_fail_delay"

	KeyCryptoKeys Key = "crypto.keys"

	KeyDeliveryTicketTTL            Key = "delivery.ticket_ttl"
	KeyDeliveryTicketMaxUses        Key = "delivery.ticket_max_uses"
	KeyDeliveryLocalDecryptMaxBytes Key = "delivery.local_decrypt_max_bytes"

	KeyUploadMaxFileBytes  Key = "upload.max_file_bytes"
	KeyUploadSessionTTL    Key = "upload.session_ttl"
	KeyUploadCacheEnabled  Key = "upload.cache_enabled"
	KeyUploadCacheDir      Key = "upload.cache_dir"
	KeyUploadCacheMaxBytes Key = "upload.cache_max_bytes"

	KeyArchiveRetentionDays   Key = "archive.retention_days"
	KeyArchiveSystemPurgeDays Key = "archive.system_purge_days"

	KeyMailReceiveEnabled   Key = "mail.receive_enabled"
	KeyMailMaxMessageBytes  Key = "mail.max_message_bytes"
	KeyMailArchivePurgeDays Key = "mail.archive_purge_days"
	KeyMailAuthPolicy       Key = "mail.auth_policy"
)

const (
	MailAuthMark         = "mark"
	MailAuthRejectDMARC  = "reject_dmarc"
	MailAuthRejectStrict = "reject_strict"
)

const (
	DefaultLocalDecryptMaxBytes int64 = 300 << 20 // 314572800 (300 MiB)
	MinLocalDecryptMaxBytes     int64 = 1 << 20   // 1048576 (1 MiB)
	MaxLocalDecryptMaxBytes     int64 = 2 << 30   // 2147483648 (2 GiB)
)

const (
	SystemModeBoth      = "both"
	SystemModeFilesOnly = "files_only"

	RegisterInvite = "invite"
	RegisterOpen   = "open"
	RegisterClosed = "closed"

	// Unlimited 是 system_config 中显式表达"不限制"的专用语义值（严禁使用 0 / 0s）。
	Unlimited = "unlimited"

	cacheTTL = 5 * time.Second
)

var (
	ErrUnknownKey   = errors.New("settings: 未知的配置项")
	ErrInvalidValue = errors.New("settings: 配置值不合法")
)

type ValueType string

const (
	TypeString   ValueType = "string"
	TypeBool     ValueType = "bool"
	TypeInt      ValueType = "int"
	TypeDuration ValueType = "duration"
	TypeCSV      ValueType = "csv"
	TypeSecret   ValueType = "secret"
)

type Descriptor struct {
	Key       Key
	Type      ValueType
	Default   string
	Validator func(string) error
}

// Runtime 是只读运行期配置快照。
type Runtime struct {
	Site struct {
		Name              string
		GuestDownload     bool
		GuestPreview      bool
		SystemMode        string
		DirectLinkEnabled bool
		APIEnabled        bool
	}
	CORS struct {
		MainEnabled bool
		MainOrigins []string
		SDKEnabled  bool
		SDKOrigins  []string
	}
	Share struct {
		MarkdownMaxChars int
		PickupTTL        *time.Duration
	}
	Auth struct {
		RegisterMode         string
		SessionTTL           time.Duration
		TrustedProxyPrefixes []netip.Prefix
		MaxFailDelay         time.Duration
	}
	Crypto struct {
		KeysJSON string
	}
	Delivery struct {
		TicketTTL            time.Duration
		TicketMaxUses        int
		LocalDecryptMaxBytes int64
	}
	Upload struct {
		MaxFileBytes  *int64
		SessionTTL    time.Duration
		CacheEnabled  bool
		CacheDir      string
		CacheMaxBytes int64
	}
	Archive struct {
		RetentionDays   int
		SystemPurgeDays int
	}
	Mail struct {
		ReceiveEnabled   bool
		MaxMessageBytes  int64
		ArchivePurgeDays int
		AuthPolicy       string
	}
	Raw map[Key]string
}

func (r Runtime) MailEnabled() bool {
	return r.Site.SystemMode != SystemModeFilesOnly
}

var registry = map[Key]Descriptor{
	KeySiteName:          {Key: KeySiteName, Type: TypeString, Default: "XiaoyuPostHub"},
	KeySiteGuestDownload: {Key: KeySiteGuestDownload, Type: TypeBool, Default: "true", Validator: validateBool},
	KeySiteGuestPreview:  {Key: KeySiteGuestPreview, Type: TypeBool, Default: "true", Validator: validateBool},
	KeySiteSystemMode: {
		Key: KeySiteSystemMode, Type: TypeString, Default: SystemModeBoth,
		Validator: validateEnum(SystemModeBoth, SystemModeFilesOnly),
	},
	KeySiteDirectLinkEnabled: {Key: KeySiteDirectLinkEnabled, Type: TypeBool, Default: "true", Validator: validateBool},
	KeySiteAPIEnabled:        {Key: KeySiteAPIEnabled, Type: TypeBool, Default: "true", Validator: validateBool},

	KeyCORSMainEnabled: {Key: KeyCORSMainEnabled, Type: TypeBool, Default: "false", Validator: validateBool},
	KeyCORSMainOrigins: {Key: KeyCORSMainOrigins, Type: TypeCSV, Default: ""},
	KeyCORSSDKEnabled:  {Key: KeyCORSSDKEnabled, Type: TypeBool, Default: "true", Validator: validateBool},
	KeyCORSSDKOrigins:  {Key: KeyCORSSDKOrigins, Type: TypeCSV, Default: "*"},

	KeyShareMarkdownMaxChars: {Key: KeyShareMarkdownMaxChars, Type: TypeInt, Default: "32768", Validator: validateIntRange(256, 1<<20)},
	KeySharePickupTTL:        {Key: KeySharePickupTTL, Type: TypeDuration, Default: Unlimited, Validator: validateDurationPosOrUnlimited},

	KeyAuthRegisterMode: {
		Key: KeyAuthRegisterMode, Type: TypeString, Default: RegisterInvite,
		Validator: validateEnum(RegisterInvite, RegisterOpen, RegisterClosed),
	},
	KeyAuthSessionTTL:     {Key: KeyAuthSessionTTL, Type: TypeDuration, Default: "720h", Validator: validateDurationPos},
	KeyAuthTrustedProxies: {Key: KeyAuthTrustedProxies, Type: TypeCSV, Default: "127.0.0.1/32,::1/128,172.16.0.0/12,10.0.0.0/8", Validator: validateCIDRList},
	KeyAuthMaxFailDelay:   {Key: KeyAuthMaxFailDelay, Type: TypeDuration, Default: "30s", Validator: validateDurationNonNeg},

	KeyCryptoKeys: {Key: KeyCryptoKeys, Type: TypeSecret, Default: ""},

	KeyDeliveryTicketTTL:            {Key: KeyDeliveryTicketTTL, Type: TypeDuration, Default: "15m", Validator: validateDurationPos},
	KeyDeliveryTicketMaxUses:        {Key: KeyDeliveryTicketMaxUses, Type: TypeInt, Default: "4096", Validator: validateIntRange(1, 1000000)},
	KeyDeliveryLocalDecryptMaxBytes: {Key: KeyDeliveryLocalDecryptMaxBytes, Type: TypeInt, Default: strconv.FormatInt(DefaultLocalDecryptMaxBytes, 10), Validator: validateLocalDecryptMaxBytes},

	KeyUploadMaxFileBytes:  {Key: KeyUploadMaxFileBytes, Type: TypeInt, Default: Unlimited, Validator: validateIntRangeOrUnlimited(1, 1<<45)},
	KeyUploadSessionTTL:    {Key: KeyUploadSessionTTL, Type: TypeDuration, Default: "24h", Validator: validateDurationPos},
	KeyUploadCacheEnabled:  {Key: KeyUploadCacheEnabled, Type: TypeBool, Default: "false", Validator: validateBool},
	KeyUploadCacheDir:      {Key: KeyUploadCacheDir, Type: TypeString, Default: ""},
	KeyUploadCacheMaxBytes: {Key: KeyUploadCacheMaxBytes, Type: TypeInt, Default: "0", Validator: validateIntRange(0, 1<<45)},

	KeyArchiveRetentionDays:   {Key: KeyArchiveRetentionDays, Type: TypeInt, Default: "7", Validator: validateIntRange(0, 3650)},
	KeyArchiveSystemPurgeDays: {Key: KeyArchiveSystemPurgeDays, Type: TypeInt, Default: "7", Validator: validateIntRange(0, 3650)},

	KeyMailReceiveEnabled:   {Key: KeyMailReceiveEnabled, Type: TypeBool, Default: "true", Validator: validateBool},
	KeyMailMaxMessageBytes:  {Key: KeyMailMaxMessageBytes, Type: TypeInt, Default: "26214400", Validator: validateIntRange(1024, 100<<20)},
	KeyMailArchivePurgeDays: {Key: KeyMailArchivePurgeDays, Type: TypeInt, Default: "30", Validator: validateIntRange(0, 3650)},
	KeyMailAuthPolicy: {
		Key: KeyMailAuthPolicy, Type: TypeString, Default: MailAuthMark,
		Validator: validateEnum(MailAuthMark, MailAuthRejectDMARC, MailAuthRejectStrict),
	},
}

// Store 是配置缓存与持久化存储器。
type Store struct {
	db  *store.DB
	box *secretbox.Box

	mu       sync.RWMutex
	runtime  Runtime
	loadedAt time.Time
	gen      uint64

	hookMu sync.RWMutex
	hooks  []func(ctx context.Context, changed []Key)
}

// NewStore 构造配置存储。
func NewStore(db *store.DB, box *secretbox.Box) *Store {
	s := &Store{db: db, box: box}
	s.runtime = buildRuntime(Defaults())
	return s
}

func Defaults() map[Key]string {
	out := make(map[Key]string, len(registry))
	for k, d := range registry {
		out[k] = d.Default
	}
	return out
}

func (s *Store) OnChange(fn func(ctx context.Context, changed []Key)) {
	s.hookMu.Lock()
	s.hooks = append(s.hooks, fn)
	s.hookMu.Unlock()
}

func (s *Store) Invalidate() {
	s.mu.Lock()
	s.loadedAt = time.Time{}
	s.gen++
	s.mu.Unlock()
}

// TryRuntime 返回最新配置并在密钥解密或数据库读取失败时返回错误（避免静默回退覆盖主 KEK）。
func (s *Store) TryRuntime(ctx context.Context) (Runtime, error) {
	if err := s.refresh(ctx); err != nil {
		return Runtime{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runtime, nil
}

func (s *Store) Runtime(ctx context.Context) Runtime {
	_ = s.refresh(ctx)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runtime
}

// IsSecretKey 返回配置项是否为受保护的密钥类型（禁止通用后台接口直接覆写或重置）。
func IsSecretKey(k Key) bool {
	desc, ok := registry[k]
	return ok && desc.Type == TypeSecret
}

func (s *Store) Get(ctx context.Context, key Key) string {
	return s.Runtime(ctx).Raw[key]
}

func (s *Store) SealSecret(plain, aad string) (string, error) {
	if plain == "" {
		return "", nil
	}
	if s.box == nil {
		return "", fmt.Errorf("未配置 master secret")
	}
	return s.box.Seal(plain, aad)
}

func (s *Store) OpenSecret(sealed, aad string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	if s.box == nil {
		return "", fmt.Errorf("未配置 master secret")
	}
	return s.box.Open(sealed, aad)
}

func (s *Store) Set(ctx context.Context, key Key, val string, by int64) error {
	return s.SetMany(ctx, map[Key]string{key: val}, by)
}

func (s *Store) SetMany(ctx context.Context, values map[Key]string, by int64) error {
	if len(values) == 0 {
		return nil
	}
	type item struct {
		key  Key
		desc Descriptor
		val  string
		enc  string
	}
	items := make([]item, 0, len(values))
	changed := make([]Key, 0, len(values))
	for k, v := range values {
		desc, ok := registry[k]
		if !ok {
			return fmt.Errorf("%w: %s", ErrUnknownKey, k)
		}
		v = strings.TrimSpace(v)
		if desc.Validator != nil {
			if err := desc.Validator(v); err != nil {
				return fmt.Errorf("%w (%s): %v", ErrInvalidValue, k, err)
			}
		}
		stored := v
		if desc.Type == TypeSecret && v != "" {
			enc, err := s.SealSecret(v, "settings:"+string(k))
			if err != nil {
				return err
			}
			stored = enc
		}
		items = append(items, item{key: k, desc: desc, val: v, enc: stored})
		changed = append(changed, k)
	}

	tx, err := s.db.W().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	for _, it := range items {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO system_config (key, value, value_type, updated_at, updated_by)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET
				value = excluded.value,
				value_type = excluded.value_type,
				updated_at = excluded.updated_at,
				updated_by = excluded.updated_by`,
			string(it.key), it.enc, string(it.desc.Type), now, by); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	s.Invalidate()
	postCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = s.refresh(postCtx)
	s.notify(postCtx, changed)
	return nil
}

func (s *Store) Reset(ctx context.Context, key Key) error {
	desc, ok := registry[key]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownKey, key)
	}
	if desc.Type == TypeSecret {
		return fmt.Errorf("%w: 密钥类配置禁止重置", ErrInvalidValue)
	}
	if _, err := s.db.W().ExecContext(ctx, `DELETE FROM system_config WHERE key = ?`, string(key)); err != nil {
		return err
	}
	s.Invalidate()
	postCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = s.refresh(postCtx)
	s.notify(postCtx, []Key{key})
	return nil
}

func (s *Store) Export(ctx context.Context) map[string]string {
	rt := s.Runtime(ctx)
	out := make(map[string]string, len(rt.Raw))
	for k, v := range rt.Raw {
		if desc, ok := registry[k]; ok && desc.Type == TypeSecret {
			continue
		}
		out[string(k)] = v
	}
	return out
}

func (s *Store) notify(ctx context.Context, changed []Key) {
	s.hookMu.RLock()
	hooks := append([]func(context.Context, []Key){}, s.hooks...)
	s.hookMu.RUnlock()
	for _, fn := range hooks {
		fn(ctx, changed)
	}
}

func (s *Store) refresh(ctx context.Context) error {
	s.mu.RLock()
	fresh := !s.loadedAt.IsZero() && time.Since(s.loadedAt) < cacheTTL
	startGen := s.gen
	s.mu.RUnlock()
	if fresh {
		return nil
	}

	merged := Defaults()
	rows, err := s.db.R().QueryContext(ctx, `SELECT key, value FROM system_config`)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		kk := Key(k)
		desc, ok := registry[kk]
		if !ok {
			continue
		}
		if desc.Type == TypeSecret && v != "" {
			plain, err := s.OpenSecret(v, "settings:"+k)
			if err != nil {
				return fmt.Errorf("解密配置项 %s 失败: %w", k, err)
			}
			v = plain
		}
		merged[kk] = v
	}
	if err := rows.Err(); err != nil {
		return err
	}

	rt := buildRuntime(merged)
	s.mu.Lock()
	if s.gen == startGen {
		s.runtime = rt
		s.loadedAt = time.Now()
	}
	s.mu.Unlock()
	return nil
}

func buildRuntime(m map[Key]string) Runtime {
	var rt Runtime
	rt.Raw = make(map[Key]string, len(m))
	for k, v := range m {
		rt.Raw[k] = v
	}
	rt.Site.Name = m[KeySiteName]
	rt.Site.GuestDownload = parseBool(m[KeySiteGuestDownload], true)
	rt.Site.GuestPreview = parseBool(m[KeySiteGuestPreview], true)
	rt.Site.SystemMode = m[KeySiteSystemMode]
	if rt.Site.SystemMode != SystemModeFilesOnly {
		rt.Site.SystemMode = SystemModeBoth
	}
	rt.Site.DirectLinkEnabled = parseBool(m[KeySiteDirectLinkEnabled], true)
	rt.Site.APIEnabled = parseBool(m[KeySiteAPIEnabled], true)

	rt.CORS.MainEnabled = parseBool(m[KeyCORSMainEnabled], false)
	rt.CORS.MainOrigins = splitCSV(m[KeyCORSMainOrigins])
	rt.CORS.SDKEnabled = parseBool(m[KeyCORSSDKEnabled], true)
	rt.CORS.SDKOrigins = splitCSV(m[KeyCORSSDKOrigins])

	rt.Share.MarkdownMaxChars = parseInt(m[KeyShareMarkdownMaxChars], 32768)
	rt.Share.PickupTTL = parseDurationPtr(m[KeySharePickupTTL])

	rt.Auth.RegisterMode = m[KeyAuthRegisterMode]
	rt.Auth.SessionTTL = parseDuration(m[KeyAuthSessionTTL], 720*time.Hour)
	rt.Auth.TrustedProxyPrefixes = parseTrustedPrefixes(m[KeyAuthTrustedProxies])
	rt.Auth.MaxFailDelay = parseDuration(m[KeyAuthMaxFailDelay], 30*time.Second)

	rt.Crypto.KeysJSON = m[KeyCryptoKeys]

	rt.Delivery.TicketTTL = parseDuration(m[KeyDeliveryTicketTTL], 15*time.Minute)
	rt.Delivery.TicketMaxUses = parseInt(m[KeyDeliveryTicketMaxUses], 4096)
	rt.Delivery.LocalDecryptMaxBytes = parseInt64Range(
		m[KeyDeliveryLocalDecryptMaxBytes],
		MinLocalDecryptMaxBytes,
		MaxLocalDecryptMaxBytes,
		DefaultLocalDecryptMaxBytes,
	)

	rt.Upload.MaxFileBytes = parsePositiveInt64Ptr(m[KeyUploadMaxFileBytes])
	rt.Upload.SessionTTL = parseDuration(m[KeyUploadSessionTTL], 24*time.Hour)
	rt.Upload.CacheEnabled = parseBool(m[KeyUploadCacheEnabled], false)
	rt.Upload.CacheDir = strings.TrimSpace(m[KeyUploadCacheDir])
	rt.Upload.CacheMaxBytes = parseInt64(m[KeyUploadCacheMaxBytes], 0)

	rt.Archive.RetentionDays = parseInt(m[KeyArchiveRetentionDays], 7)
	rt.Archive.SystemPurgeDays = parseInt(m[KeyArchiveSystemPurgeDays], 7)

	rt.Mail.ReceiveEnabled = parseBool(m[KeyMailReceiveEnabled], true)
	rt.Mail.MaxMessageBytes = int64(parseInt(m[KeyMailMaxMessageBytes], 26214400))
	rt.Mail.ArchivePurgeDays = parseInt(m[KeyMailArchivePurgeDays], 30)
	switch m[KeyMailAuthPolicy] {
	case MailAuthRejectDMARC, MailAuthRejectStrict:
		rt.Mail.AuthPolicy = m[KeyMailAuthPolicy]
	default:
		rt.Mail.AuthPolicy = MailAuthMark
	}
	return rt
}

func parseBool(s string, def bool) bool {
	if s == "" {
		return def
	}
	v, err := strconv.ParseBool(s)
	if err != nil {
		return def
	}
	return v
}

func parseInt(s string, def int) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}

func parseInt64(s string, def int64) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return def
	}
	return v
}

func parseInt64Range(s string, minV, maxV, def int64) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || v < minV || v > maxV {
		return def
	}
	return v
}

func parseDuration(s string, def time.Duration) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		return def
	}
	return d
}

func parseDurationPtr(s string) *time.Duration {
	v := strings.TrimSpace(s)
	if v == "" || strings.EqualFold(v, Unlimited) {
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return nil
	}
	return &d
}

func parsePositiveInt64Ptr(s string) *int64 {
	v := strings.TrimSpace(s)
	if v == "" || strings.EqualFold(v, Unlimited) {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return nil
	}
	return &n
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func parseTrustedPrefixes(raw string) []netip.Prefix {
	var out []netip.Prefix
	for _, item := range splitCSV(raw) {
		if p, err := netip.ParsePrefix(item); err == nil {
			out = append(out, p.Masked())
			continue
		}
		if addr, err := netip.ParseAddr(item); err == nil {
			addr = addr.Unmap()
			out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return out
}

func validateBool(s string) error {
	_, err := strconv.ParseBool(s)
	return err
}

func validateEnum(allowed ...string) func(string) error {
	return func(s string) error {
		for _, a := range allowed {
			if s == a {
				return nil
			}
		}
		return fmt.Errorf("必须是 %v 之一", allowed)
	}
}

func validateIntRange(minV, maxV int64) func(string) error {
	return func(s string) error {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return err
		}
		if v < minV || v > maxV {
			return fmt.Errorf("必须在 %d 到 %d 之间", minV, maxV)
		}
		return nil
	}
}

func validateLocalDecryptMaxBytes(s string) error {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("必须是整数，且在 %d 到 %d 字节之间（1 MiB ~ 2 GiB）", MinLocalDecryptMaxBytes, MaxLocalDecryptMaxBytes)
	}
	if v < MinLocalDecryptMaxBytes || v > MaxLocalDecryptMaxBytes {
		return fmt.Errorf("必须在 %d 到 %d 字节之间（1 MiB ~ 2 GiB）", MinLocalDecryptMaxBytes, MaxLocalDecryptMaxBytes)
	}
	return nil
}

func validateIntRangeOrUnlimited(minV, maxV int64) func(string) error {
	return func(s string) error {
		if strings.EqualFold(strings.TrimSpace(s), Unlimited) {
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return err
		}
		if v == 0 {
			return fmt.Errorf("不能使用 0 表示不限制，请填写 %q 或 %d~%d", Unlimited, minV, maxV)
		}
		if v < minV || v > maxV {
			return fmt.Errorf("必须在 %d 到 %d 之间（或填 %q 表示不限制）", minV, maxV, Unlimited)
		}
		return nil
	}
}

func validateDurationPos(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	if d <= 0 {
		return fmt.Errorf("必须大于 0")
	}
	return nil
}

func validateDurationPosOrUnlimited(s string) error {
	if strings.EqualFold(strings.TrimSpace(s), Unlimited) {
		return nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	if d <= 0 {
		return fmt.Errorf("必须大于 0，不限制请填写 %q", Unlimited)
	}
	return nil
}

func validateDurationNonNeg(s string) error {
	d, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	if d < 0 {
		return fmt.Errorf("不得为负")
	}
	return nil
}

func validateCIDRList(s string) error {
	for _, part := range splitCSV(s) {
		if _, err := netip.ParsePrefix(part); err != nil {
			if _, aerr := netip.ParseAddr(part); aerr != nil {
				return fmt.Errorf("非法 IP/CIDR: %q", part)
			}
		}
	}
	return nil
}
