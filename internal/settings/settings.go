// Package settings 管理运行期可热更新的系统配置，敏感项通过 secretbox 加密落库。
package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/secretbox"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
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

	KeyDeliveryDefaultPolicy Key = "delivery.default_policy"
	KeyDeliveryTicketTTL     Key = "delivery.ticket_ttl"
	KeyDeliveryTicketMaxUses Key = "delivery.ticket_max_uses"

	KeyUploadMaxFileBytes   Key = "upload.max_file_bytes"
	KeyUploadSessionTTL     Key = "upload.session_ttl"
	KeyUploadDefaultChunkMB Key = "upload.default_chunk_mb"

	KeyArchiveRetentionDays Key = "archive.retention_days"

	KeyMailReceiveEnabled    Key = "mail.receive_enabled"
	KeyMailMaxMessageBytes   Key = "mail.max_message_bytes"
	KeyMailArchivePurgeDays  Key = "mail.archive_purge_days"
)

const (
	SystemModeBoth      = "both"
	SystemModeFilesOnly = "files_only"

	RegisterInvite = "invite"
	RegisterOpen   = "open"
	RegisterClosed = "closed"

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
		PickupTTL        time.Duration
	}
	Auth struct {
		RegisterMode   string
		SessionTTL     time.Duration
		TrustedProxies string
		MaxFailDelay   time.Duration
	}
	Crypto struct {
		KeysJSON string
	}
	Delivery struct {
		DefaultPolicy storage.DeliveryPolicy
		TicketTTL     time.Duration
		TicketMaxUses int
	}
	Upload struct {
		MaxFileBytes   int64
		SessionTTL     time.Duration
		DefaultChunkMB int
	}
	Archive struct {
		RetentionDays int
	}
	Mail struct {
		ReceiveEnabled  bool
		MaxMessageBytes int64
		ArchivePurgeDays int
	}
	Raw map[Key]string
}

func (r Runtime) MailEnabled() bool {
	return r.Site.SystemMode != SystemModeFilesOnly
}

var registry = map[Key]Descriptor{
	KeySiteName: {Key: KeySiteName, Type: TypeString, Default: "XiaoyuPostHub"},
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
	KeySharePickupTTL:        {Key: KeySharePickupTTL, Type: TypeDuration, Default: "0s", Validator: validateDurationNonNeg},

	KeyAuthRegisterMode: {
		Key: KeyAuthRegisterMode, Type: TypeString, Default: RegisterInvite,
		Validator: validateEnum(RegisterInvite, RegisterOpen, RegisterClosed),
	},
	KeyAuthSessionTTL:     {Key: KeyAuthSessionTTL, Type: TypeDuration, Default: "720h", Validator: validateDurationPos},
	KeyAuthTrustedProxies: {Key: KeyAuthTrustedProxies, Type: TypeCSV, Default: "127.0.0.1/32,::1/128,172.16.0.0/12,10.0.0.0/8", Validator: validateCIDRList},
	KeyAuthMaxFailDelay:   {Key: KeyAuthMaxFailDelay, Type: TypeDuration, Default: "30s", Validator: validateDurationNonNeg},

	KeyCryptoKeys: {Key: KeyCryptoKeys, Type: TypeSecret, Default: ""},

	KeyDeliveryDefaultPolicy: {
		Key: KeyDeliveryDefaultPolicy, Type: TypeString, Default: string(storage.DeliveryProxyPreferred),
		Validator: validateEnum(string(storage.DeliveryDirectPreferred), string(storage.DeliveryProxyPreferred), string(storage.DeliveryProxyDecryptOnly)),
	},
	KeyDeliveryTicketTTL:     {Key: KeyDeliveryTicketTTL, Type: TypeDuration, Default: "15m", Validator: validateDurationPos},
	KeyDeliveryTicketMaxUses: {Key: KeyDeliveryTicketMaxUses, Type: TypeInt, Default: "4096", Validator: validateIntRange(1, 1000000)},

	KeyUploadMaxFileBytes:   {Key: KeyUploadMaxFileBytes, Type: TypeInt, Default: "0", Validator: validateIntRange(0, 1<<45)},
	KeyUploadSessionTTL:     {Key: KeyUploadSessionTTL, Type: TypeDuration, Default: "24h", Validator: validateDurationPos},
	KeyUploadDefaultChunkMB: {Key: KeyUploadDefaultChunkMB, Type: TypeInt, Default: "8", Validator: validateIntRange(1, 128)},

	KeyArchiveRetentionDays: {Key: KeyArchiveRetentionDays, Type: TypeInt, Default: "7", Validator: validateIntRange(0, 3650)},

	KeyMailReceiveEnabled:   {Key: KeyMailReceiveEnabled, Type: TypeBool, Default: "true", Validator: validateBool},
	KeyMailMaxMessageBytes:  {Key: KeyMailMaxMessageBytes, Type: TypeInt, Default: "26214400", Validator: validateIntRange(1024, 100<<20)},
	KeyMailArchivePurgeDays: {Key: KeyMailArchivePurgeDays, Type: TypeInt, Default: "30", Validator: validateIntRange(0, 3650)},
}

// Store 是配置缓存与持久化存储器。
type Store struct {
	db  *store.DB
	box *secretbox.Box

	mu       sync.RWMutex
	raw      map[Key]string
	runtime  Runtime
	loadedAt time.Time

	hookMu sync.RWMutex
	hooks  []func(ctx context.Context, changed []Key)
}

// NewStore 构造配置存储。
func NewStore(db *store.DB, box *secretbox.Box) *Store {
	s := &Store{db: db, box: box, raw: Defaults()}
	s.runtime = buildRuntime(s.raw)
	return s
}

func Defaults() map[Key]string {
	out := make(map[Key]string, len(registry))
	for k, d := range registry {
		out[k] = d.Default
	}
	return out
}

func Descriptors() []Descriptor {
	out := make([]Descriptor, 0, len(registry))
	for _, d := range registry {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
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
	s.mu.Unlock()
}

func (s *Store) Runtime(ctx context.Context) Runtime {
	s.refresh(ctx)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.runtime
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
	s.refresh(ctx)
	s.notify(ctx, changed)
	return nil
}

func (s *Store) Reset(ctx context.Context, key Key) error {
	if _, ok := registry[key]; !ok {
		return fmt.Errorf("%w: %s", ErrUnknownKey, key)
	}
	if _, err := s.db.W().ExecContext(ctx, `DELETE FROM system_config WHERE key = ?`, string(key)); err != nil {
		return err
	}
	s.Invalidate()
	s.refresh(ctx)
	s.notify(ctx, []Key{key})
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

func (s *Store) Import(ctx context.Context, raw map[string]string, by int64) error {
	filtered := make(map[Key]string)
	for k, v := range raw {
		kk := Key(k)
		if desc, ok := registry[kk]; ok && desc.Type != TypeSecret {
			filtered[kk] = v
		}
	}
	return s.SetMany(ctx, filtered, by)
}

func (s *Store) notify(ctx context.Context, changed []Key) {
	s.hookMu.RLock()
	hooks := append([]func(context.Context, []Key){}, s.hooks...)
	s.hookMu.RUnlock()
	for _, fn := range hooks {
		fn(ctx, changed)
	}
}

func (s *Store) refresh(ctx context.Context) {
	s.mu.RLock()
	fresh := !s.loadedAt.IsZero() && time.Since(s.loadedAt) < cacheTTL
	s.mu.RUnlock()
	if fresh {
		return
	}

	merged := Defaults()
	rows, err := s.db.R().QueryContext(ctx, `SELECT key, value FROM system_config`)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	}
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				continue
			}
			kk := Key(k)
			desc, ok := registry[kk]
			if !ok {
				continue
			}
			if desc.Type == TypeSecret && v != "" {
				plain, err := s.OpenSecret(v, "settings:"+k)
				if err != nil {
					continue
				}
				v = plain
			}
			merged[kk] = v
		}
	}

	rt := buildRuntime(merged)
	s.mu.Lock()
	s.raw = merged
	s.runtime = rt
	s.loadedAt = time.Now()
	s.mu.Unlock()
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
	rt.Share.PickupTTL = parseDuration(m[KeySharePickupTTL], 0)

	rt.Auth.RegisterMode = m[KeyAuthRegisterMode]
	rt.Auth.SessionTTL = parseDuration(m[KeyAuthSessionTTL], 720*time.Hour)
	rt.Auth.TrustedProxies = m[KeyAuthTrustedProxies]
	rt.Auth.MaxFailDelay = parseDuration(m[KeyAuthMaxFailDelay], 30*time.Second)

	rt.Crypto.KeysJSON = m[KeyCryptoKeys]

	rt.Delivery.DefaultPolicy = storage.DeliveryPolicy(m[KeyDeliveryDefaultPolicy])
	rt.Delivery.TicketTTL = parseDuration(m[KeyDeliveryTicketTTL], 15*time.Minute)
	rt.Delivery.TicketMaxUses = parseInt(m[KeyDeliveryTicketMaxUses], 4096)

	rt.Upload.MaxFileBytes = int64(parseInt(m[KeyUploadMaxFileBytes], 0))
	rt.Upload.SessionTTL = parseDuration(m[KeyUploadSessionTTL], 24*time.Hour)
	rt.Upload.DefaultChunkMB = parseInt(m[KeyUploadDefaultChunkMB], 8)

	rt.Archive.RetentionDays = parseInt(m[KeyArchiveRetentionDays], 7)

	rt.Mail.ReceiveEnabled = parseBool(m[KeyMailReceiveEnabled], true)
	rt.Mail.MaxMessageBytes = int64(parseInt(m[KeyMailMaxMessageBytes], 26214400))
	rt.Mail.ArchivePurgeDays = parseInt(m[KeyMailArchivePurgeDays], 30)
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

func parseDuration(s string, def time.Duration) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		return def
	}
	return d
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
