package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/clientip"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

const (
	AccountMinChars = 3
	AccountMaxChars = 16
)

// validateAccount 校验账号名：3-16 个字符（按 Unicode 字符数计，支持中文、英文与符号），且不包含空格或控制字符。
func validateAccount(account string) error {
	length := utf8.RuneCountInString(account)
	if length < AccountMinChars {
		return fmt.Errorf("%w: 账号至少需要 %d 个字符", ErrBadRequest, AccountMinChars)
	}
	if length > AccountMaxChars {
		return fmt.Errorf("%w: 账号最多 %d 个字符", ErrBadRequest, AccountMaxChars)
	}
	for _, r := range account {
		if r <= 0x1F || r == 0x7F || unicode.IsSpace(r) {
			return fmt.Errorf("%w: 账号不能包含空格或控制字符", ErrBadRequest)
		}
	}
	return nil
}

type SetupStatus struct {
	NeedsSetup           bool                         `json:"needsSetup"`
	SiteName             string                       `json:"siteName"`
	SystemMode           string                       `json:"systemMode"`
	MailEnabled          bool                         `json:"mailEnabled"`
	RegisterMode         string                       `json:"registerMode"`
	GuestDownload        bool                         `json:"guestDownload"`
	GuestPreview         bool                         `json:"guestPreview"`
	DirectLinkEnabled    bool                         `json:"directLinkEnabled"`
	APIEnabled           bool                         `json:"apiEnabled"`
	LocalDecryptMaxBytes int64                        `json:"localDecryptMaxBytes"`
	StorageConfigured    bool                         `json:"storageConfigured"`
	StorageCount         int                          `json:"storageCount"`
	EncryptionConfigured bool                         `json:"encryptionConfigured"`
	ObjectProviders      []storage.ObjectProviderInfo `json:"objectProviders"`
}

type AuthSessionResult struct {
	Token               string         `json:"token"`
	ExpiresAt           int64          `json:"expiresAt"`
	User                PublicUserView `json:"user"`
	KeyID               int64          `json:"keyId,omitempty"`
	EncryptionKey       string         `json:"encryptionKey,omitempty"`
	EncryptionGenerated bool           `json:"encryptionGenerated,omitempty"`
}

type PublicUserView struct {
	ID               int64             `json:"id"`
	Account          string            `json:"account"`
	DisplayName      string            `json:"displayName"`
	GroupName        string            `json:"groupName"`
	GroupDisplayName string            `json:"groupDisplayName"`
	GroupPriority    int               `json:"groupPriority"`
	Permissions      int64             `json:"permissions"`
	PermissionExt    string            `json:"permissionExt"`
	DefaultStorageID string            `json:"defaultStorageId,omitempty"`
	Quotas           map[string]*int64 `json:"quotas"`
	StorageUsed      int64             `json:"storageUsed"`
	MailStorageUsed  int64             `json:"mailStorageUsed"`
	Status           store.UserStatus  `json:"status"`
	CreatedAt        int64             `json:"createdAt"`
	LastLoginAt      int64             `json:"lastLoginAt"`
}

func (s *Service) SetupStatus(ctx context.Context) (SetupStatus, error) {
	cnt, err := s.DB.CountUsers(ctx)
	if err != nil {
		return SetupStatus{}, err
	}
	rt := s.Settings.Runtime(ctx)
	pools := s.Storage.List()
	activeCount := 0
	for _, p := range pools {
		if p.Status == "active" {
			activeCount++
		}
	}
	return SetupStatus{
		NeedsSetup:           cnt == 0,
		SiteName:             rt.Site.Name,
		SystemMode:           rt.Site.SystemMode,
		MailEnabled:          rt.MailEnabled(),
		RegisterMode:         rt.Auth.RegisterMode,
		GuestDownload:        rt.Site.GuestDownload,
		GuestPreview:         rt.Site.GuestPreview,
		DirectLinkEnabled:    rt.Site.DirectLinkEnabled,
		APIEnabled:           rt.Site.APIEnabled,
		LocalDecryptMaxBytes: rt.Delivery.LocalDecryptMaxBytes,
		StorageConfigured:    activeCount > 0,
		StorageCount:         len(pools),
		EncryptionConfigured: s.hasAnyKEK(),
		ObjectProviders:      storage.ListObjectProviders(),
	}, nil
}

// SetupToken 返回一次性随机初始化验证码；站点已完成初始化时返回空串。
func (s *Service) SetupToken(ctx context.Context) string {
	cnt, err := s.DB.CountUsers(ctx)
	if err != nil || cnt > 0 {
		return ""
	}
	s.setupMu.Lock()
	defer s.setupMu.Unlock()
	return s.setupTokenLocked()
}

func (s *Service) setupTokenLocked() string {
	if s.setupToken == "" {
		buf := make([]byte, 16)
		if _, err := rand.Read(buf); err != nil {
			return ""
		}
		s.setupToken = base64.RawURLEncoding.EncodeToString(buf)
	}
	return s.setupToken
}

func verifySetupTokenConstTime(expected, actual string) bool {
	exp := strings.TrimSpace(expected)
	act := strings.TrimSpace(actual)
	if exp == "" || len(exp) != len(act) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(exp), []byte(act)) == 1
}

func validatePassword(pw string) error {
	if utf8.RuneCountInString(pw) < 8 || len(pw) > 72 {
		return fmt.Errorf("%w: 密码长度需为 8~72 个字符", ErrBadRequest)
	}
	return nil
}

func hashUserPassword(pw string) (string, error) {
	if err := validatePassword(pw); err != nil {
		return "", err
	}
	return auth.HashPassword(pw)
}

// ValidateSetupStep 分步校验初始化引导参数（不写入数据库状态）。
func (s *Service) ValidateSetupStep(ctx context.Context, step, token, account, password, encryptionKey string) error {
	cnt, err := s.DB.CountUsers(ctx)
	if err != nil {
		return err
	}
	if cnt > 0 {
		return fmt.Errorf("%w: 系统已完成初始化", ErrConflict)
	}

	switch strings.TrimSpace(step) {
	case "token":
		expected := s.SetupToken(ctx)
		if !verifySetupTokenConstTime(expected, token) {
			return fmt.Errorf("%w: 初始化口令不正确，请对照服务端启动日志重新填写", ErrForbidden)
		}
		return nil
	case "admin":
		if err := validateAccount(strings.TrimSpace(account)); err != nil {
			return err
		}
		return validatePassword(password)
	case "encryption":
		if strings.TrimSpace(encryptionKey) == "" {
			return nil
		}
		if _, err := DecodeEncryptionKey(encryptionKey); err != nil {
			return fmt.Errorf("%w: 文件加密密钥格式不正确：%v", ErrBadRequest, err)
		}
		return nil
	default:
		return nil
	}
}

// SetupAdmin 初始化系统首个管理员账户及站点基础设置（含首个文件加密密钥）。
func (s *Service) SetupAdmin(ctx context.Context, token, account, password, displayName, siteName, systemMode, encryptionKey, ip, ua string) (AuthSessionResult, error) {
	s.setupMu.Lock()
	defer s.setupMu.Unlock()

	cnt, err := s.DB.CountUsers(ctx)
	if err != nil {
		return AuthSessionResult{}, err
	}
	if cnt > 0 {
		return AuthSessionResult{}, fmt.Errorf("%w: 系统已完成初始化", ErrConflict)
	}
	if !verifySetupTokenConstTime(s.setupTokenLocked(), token) {
		return AuthSessionResult{}, fmt.Errorf("%w: 初始化口令不正确，请查看服务端启动日志中的 SETUP TOKEN", ErrForbidden)
	}
	account = strings.TrimSpace(account)
	if err := validateAccount(account); err != nil {
		return AuthSessionResult{}, err
	}
	if displayName == "" {
		displayName = account
	}
	hash, err := hashUserPassword(password)
	if err != nil {
		return AuthSessionResult{}, err
	}

	var rawKEK []byte
	var generatedKey string
	generated := false
	if strings.TrimSpace(encryptionKey) == "" {
		rawKEK, generatedKey, err = GenerateEncryptionKey()
		if err != nil {
			return AuthSessionResult{}, err
		}
		generated = true
	} else {
		rawKEK, err = DecodeEncryptionKey(encryptionKey)
		if err != nil {
			return AuthSessionResult{}, fmt.Errorf("%w: 文件加密密钥格式不正确：%v", ErrBadRequest, err)
		}
	}

	const setupKeyID int64 = 1
	keyringPayload, err := json.Marshal(CryptoKeyring{
		NextID: setupKeyID + 1,
		Keys: []CryptoKeyEntry{
			{ID: setupKeyID, Key: base64.StdEncoding.EncodeToString(rawKEK)},
		},
	})
	if err != nil {
		return AuthSessionResult{}, err
	}

	updates := map[settings.Key]string{
		settings.KeyCryptoKeys: string(keyringPayload),
	}
	if strings.TrimSpace(siteName) != "" {
		updates[settings.KeySiteName] = strings.TrimSpace(siteName)
	}
	if systemMode == settings.SystemModeBoth || systemMode == settings.SystemModeFilesOnly {
		updates[settings.KeySiteSystemMode] = systemMode
	}
	if err := s.Settings.SetMany(ctx, updates, 0); err != nil {
		return AuthSessionResult{}, err
	}
	if err := s.reloadKeyring(ctx); err != nil {
		return AuthSessionResult{}, err
	}

	u, err := s.DB.CreateUser(ctx, store.User{
		Account:      account,
		DisplayName:  displayName,
		PasswordHash: hash,
		GroupName:    perm.GroupAdmin,
		Status:       store.UserEnabled,
	})
	if err != nil {
		return AuthSessionResult{}, err
	}
	s.setupToken = ""

	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: u.ID, ActorName: u.Account, Action: "system.setup", Target: u.Account,
		Detail: fmt.Sprintf("keyId=%d generated=%v", setupKeyID, generated), IP: ip,
	})
	res, err := s.issueSession(ctx, u, ip, ua)
	if err != nil {
		return AuthSessionResult{}, err
	}
	res.KeyID = setupKeyID
	res.EncryptionGenerated = generated
	if generated {
		res.EncryptionKey = generatedKey
	}
	return res, nil
}

func (s *Service) Register(ctx context.Context, account, password, displayName, inviteCode, ip, ua string) (AuthSessionResult, error) {
	cnt, err := s.DB.CountUsers(ctx)
	if err != nil {
		return AuthSessionResult{}, err
	}
	if cnt == 0 {
		return AuthSessionResult{}, fmt.Errorf("%w: 系统尚未完成初始化", ErrForbidden)
	}
	rt := s.Settings.Runtime(ctx)
	if rt.Auth.RegisterMode == settings.RegisterClosed {
		return AuthSessionResult{}, fmt.Errorf("%w: 当前站点已关闭注册", ErrForbidden)
	}

	groupName := perm.GroupNormal
	var inv store.InviteCode
	if rt.Auth.RegisterMode == settings.RegisterInvite || strings.TrimSpace(inviteCode) != "" {
		inviteCode = strings.TrimSpace(inviteCode)
		if inviteCode == "" {
			return AuthSessionResult{}, fmt.Errorf("%w: 注册需要提供邀请码", ErrBadRequest)
		}
		var err error
		inv, err = s.DB.GetInviteByCode(ctx, inviteCode)
		if err != nil {
			return AuthSessionResult{}, fmt.Errorf("%w: 邀请码无效", ErrBadRequest)
		}
		now := time.Now().Unix()
		if inv.Status != 1 || (inv.ExpiresAt != nil && *inv.ExpiresAt <= now) || (inv.MaxUses != nil && inv.UsedCount >= *inv.MaxUses) {
			return AuthSessionResult{}, fmt.Errorf("%w: 邀请码已失效或次数耗尽", ErrBadRequest)
		}
		if inv.GroupName != "" {
			groupName = inv.GroupName
		}
	}

	account = strings.TrimSpace(account)
	if err := validateAccount(account); err != nil {
		return AuthSessionResult{}, err
	}
	if displayName == "" {
		displayName = account
	}
	hash, err := hashUserPassword(password)
	if err != nil {
		return AuthSessionResult{}, err
	}
	var u store.User
	if inv.ID > 0 {
		u, err = s.DB.CreateUserWithInvite(ctx, store.User{
			Account: account, DisplayName: displayName, PasswordHash: hash,
			GroupName: groupName, Status: store.UserEnabled,
		}, inv.Code, time.Now().Unix())
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return AuthSessionResult{}, fmt.Errorf("%w: 邀请码无效", ErrBadRequest)
			}
			if errors.Is(err, store.ErrConflict) {
				return AuthSessionResult{}, fmt.Errorf("%w: 账号已存在或邀请码已被用完", ErrConflict)
			}
			return AuthSessionResult{}, err
		}
	} else {
		u, err = s.DB.CreateUser(ctx, store.User{
			Account: account, DisplayName: displayName, PasswordHash: hash,
			GroupName: groupName, Status: store.UserEnabled,
		})
		if err != nil {
			if errors.Is(err, store.ErrConflict) {
				return AuthSessionResult{}, fmt.Errorf("%w: 账号已存在", ErrConflict)
			}
			return AuthSessionResult{}, err
		}
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: u.ID, ActorName: u.Account, Action: "user.register", Target: u.Account, IP: ip,
	})
	return s.issueSession(ctx, u, ip, ua)
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

func (s *Service) Login(ctx context.Context, account, password, ip, ua string) (AuthSessionResult, error) {
	account = strings.TrimSpace(account)
	acctKey := strings.ToLower(account) + "|" + ip
	ipKey := "ip|" + clientip.Prefix(ipAddrOrInvalid(ip), 24, 64)
	now := time.Now()
	if wait := maxDuration(s.Throttle.Check(acctKey, now), s.Throttle.Check(ipKey, now)); wait > 0 {
		return AuthSessionResult{}, fmt.Errorf("%w: 请 %d 秒后再试", ErrTooManyRequests, int(wait.Seconds())+1)
	}
	u, err := s.DB.GetUserByAccount(ctx, account)
	if err != nil || !auth.VerifyPassword(u.PasswordHash, password) {
		s.Throttle.RecordFailure(acctKey, now)
		s.Throttle.RecordFailure(ipKey, now)
		return AuthSessionResult{}, ErrUnauthorized
	}
	if u.Status != store.UserEnabled {
		return AuthSessionResult{}, fmt.Errorf("%w: 账号已被禁用", ErrForbidden)
	}
	s.Throttle.Reset(acctKey)
	s.Throttle.Reset(ipKey)
	nowUnix := time.Now().Unix()
	u.LastLoginAt = nowUnix
	_ = s.DB.UpdateUserLastLogin(ctx, u.ID, nowUnix)
	return s.issueSession(ctx, u, ip, ua)
}

func (s *Service) issueSession(ctx context.Context, u store.User, ip, ua string) (AuthSessionResult, error) {
	rawTok, tokHash, err := auth.GenerateOpaqueToken(32)
	if err != nil {
		return AuthSessionResult{}, err
	}
	ttl := s.Settings.Runtime(ctx).Auth.SessionTTL
	if ttl <= 0 {
		ttl = 720 * time.Hour
	}
	exp := time.Now().Add(ttl).Unix()
	if err := s.DB.CreateSession(ctx, store.Session{
		TokenHash: tokHash,
		UserID:    u.ID,
		IP:        ip,
		UserAgent: ua,
		ExpiresAt: exp,
	}); err != nil {
		return AuthSessionResult{}, err
	}
	view, err := s.BuildUserView(ctx, u)
	if err != nil {
		return AuthSessionResult{}, err
	}
	return AuthSessionResult{Token: rawTok, ExpiresAt: exp, User: view}, nil
}

func (s *Service) Logout(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	return s.DB.DeleteSession(ctx, auth.HashToken(rawToken))
}

func (s *Service) Authenticate(ctx context.Context, token, ip, ua string) (Principal, error) {
	p := Principal{IP: ip, UserAgent: ua}
	token = strings.TrimSpace(token)
	if token == "" {
		g, _ := s.DB.GetUserGroup(ctx, perm.GroupGuest)
		q, _ := s.DB.GetGroupQuotas(ctx, perm.GroupGuest)
		p.IsGuest = true
		p.Group = g
		p.Quotas = q
		return p, nil
	}

	if auth.IsAPIKeyToken(token) {
		rt := s.Settings.Runtime(ctx)
		if !rt.Site.APIEnabled {
			return Principal{}, fmt.Errorf("%w: 站点未启用 API Key", ErrForbidden)
		}
		ak, err := s.DB.GetAPIKeyByHash(ctx, auth.HashToken(token))
		if err != nil {
			return Principal{}, ErrUnauthorized
		}
		if ak.ExpiresAt != nil && *ak.ExpiresAt <= time.Now().Unix() {
			return Principal{}, ErrUnauthorized
		}
		u, err := s.DB.GetUserByID(ctx, ak.UserID)
		if err != nil || u.Status != store.UserEnabled {
			return Principal{}, ErrUnauthorized
		}
		g, err := s.DB.GetUserGroup(ctx, u.GroupName)
		if err != nil {
			return Principal{}, err
		}
		if !perm.Has(g.Permissions, perm.API) {
			return Principal{}, fmt.Errorf("%w: 用户组未授予 API 权限", ErrForbidden)
		}
		q, _ := s.DB.GetGroupQuotas(ctx, g.Name)
		nowUnix := time.Now().Unix()
		if nowUnix-ak.LastUsedAt >= 60 {
			_ = s.DB.TouchAPIKey(ctx, ak.ID, nowUnix)
		}
		p.User = u
		p.Group = g
		p.Quotas = q
		p.APIKeyID = ak.ID
		p.Scopes = ak.Scopes
		p.Workspace = ak.Workspace
		return p, nil
	}

	sess, err := s.DB.GetSession(ctx, auth.HashToken(token))
	if err != nil || sess.ExpiresAt <= time.Now().Unix() {
		return Principal{}, ErrUnauthorized
	}
	u, err := s.DB.GetUserByID(ctx, sess.UserID)
	if err != nil || u.Status != store.UserEnabled {
		return Principal{}, ErrUnauthorized
	}
	g, err := s.DB.GetUserGroup(ctx, u.GroupName)
	if err != nil {
		return Principal{}, err
	}
	q, _ := s.DB.GetGroupQuotas(ctx, g.Name)
	nowUnix := time.Now().Unix()
	if nowUnix-sess.LastSeenAt >= 60 {
		_ = s.DB.TouchSession(ctx, sess.TokenHash, nowUnix)
	}
	p.User = u
	p.Group = g
	p.Quotas = q
	return p, nil
}

func (s *Service) BuildUserView(ctx context.Context, u store.User) (PublicUserView, error) {
	g, err := s.DB.GetUserGroup(ctx, u.GroupName)
	if err != nil {
		return PublicUserView{}, err
	}
	q, _ := s.DB.GetGroupQuotas(ctx, g.Name)
	return s.BuildUserViewWithGroup(ctx, u, g, q), nil
}

// BuildUserViewWithGroup 基于已加载的用户组与配额构造公开用户视图，避免批量场景下重复查询。
func (s *Service) BuildUserViewWithGroup(ctx context.Context, u store.User, g store.UserGroup, quotas map[string]*int64) PublicUserView {
	used, _ := s.DB.UserStorageUsed(ctx, u.ID)
	mailUsed, _ := s.DB.UserMailStorageUsed(ctx, u.ID)
	return BuildUserViewWithUsage(u, g, quotas, used, mailUsed)
}

// BuildUserViewWithUsage 基于预先批量查询的组、配额与已用空间组装公开用户视图，零额外数据库往返。
func BuildUserViewWithUsage(u store.User, g store.UserGroup, quotas map[string]*int64, storageUsed, mailUsed int64) PublicUserView {
	return PublicUserView{
		ID:               u.ID,
		Account:          u.Account,
		DisplayName:      u.DisplayName,
		GroupName:        u.GroupName,
		GroupDisplayName: g.DisplayName,
		GroupPriority:    g.Priority,
		Permissions:      g.Permissions,
		PermissionExt:    g.PermissionExt,
		DefaultStorageID: g.DefaultStorageID,
		Quotas:           quotas,
		StorageUsed:      storageUsed,
		MailStorageUsed:  mailUsed,
		Status:           u.Status,
		CreatedAt:        u.CreatedAt,
		LastLoginAt:      u.LastLoginAt,
	}
}

func (s *Service) UpdateProfile(ctx context.Context, p Principal, displayName string) (PublicUserView, error) {
	if p.IsGuest {
		return PublicUserView{}, ErrUnauthorized
	}
	if p.APIKeyID != "" {
		return PublicUserView{}, ErrForbidden
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" || utf8.RuneCountInString(displayName) > 64 {
		return PublicUserView{}, fmt.Errorf("%w: 昵称长度需为 1~64", ErrBadRequest)
	}
	p.User.DisplayName = displayName
	if err := s.DB.UpdateUserDisplayName(ctx, p.User.ID, displayName); err != nil {
		return PublicUserView{}, err
	}
	return s.BuildUserViewWithGroup(ctx, p.User, p.Group, p.Quotas), nil
}

func (s *Service) ChangePassword(ctx context.Context, p Principal, oldPass, newPass string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if p.APIKeyID != "" {
		return ErrForbidden
	}
	throttleKey := fmt.Sprintf("chpwd|%d|%s", p.User.ID, p.IP)
	now := time.Now()
	if wait := s.Throttle.Check(throttleKey, now); wait > 0 {
		return fmt.Errorf("%w: 请 %d 秒后再试", ErrTooManyRequests, int(wait.Seconds())+1)
	}
	if !auth.VerifyPassword(p.User.PasswordHash, oldPass) {
		s.Throttle.RecordFailure(throttleKey, now)
		return fmt.Errorf("%w: 原密码不正确", ErrBadRequest)
	}
	s.Throttle.Reset(throttleKey)
	hash, err := hashUserPassword(newPass)
	if err != nil {
		return err
	}
	p.User.PasswordHash = hash
	if err := s.DB.UpdateUserPasswordHash(ctx, p.User.ID, hash); err != nil {
		return err
	}
	return s.DB.DeleteUserSessions(ctx, p.User.ID)
}
