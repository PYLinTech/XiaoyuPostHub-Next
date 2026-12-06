package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

var validAccountRe = regexp.MustCompile(`^[a-zA-Z0-9._-]{3,40}$`)

type SetupStatus struct {
	NeedsSetup        bool   `json:"needsSetup"`
	SiteName          string `json:"siteName"`
	SystemMode        string `json:"systemMode"`
	MailEnabled       bool   `json:"mailEnabled"`
	RegisterMode      string `json:"registerMode"`
	GuestDownload     bool   `json:"guestDownload"`
	GuestPreview      bool   `json:"guestPreview"`
	DirectLinkEnabled bool   `json:"directLinkEnabled"`
	APIEnabled        bool   `json:"apiEnabled"`
	StorageConfigured bool   `json:"storageConfigured"`
	StorageCount      int    `json:"storageCount"`
}

type AuthSessionResult struct {
	Token     string          `json:"token"`
	ExpiresAt int64           `json:"expiresAt"`
	User      PublicUserView  `json:"user"`
}

type PublicUserView struct {
	ID               int64            `json:"id"`
	Account          string           `json:"account"`
	DisplayName      string           `json:"displayName"`
	GroupName        string           `json:"groupName"`
	Permissions      int64            `json:"permissions"`
	PermissionExt    string           `json:"permissionExt"`
	DefaultStorageID string           `json:"defaultStorageId,omitempty"`
	Quotas           map[string]int64 `json:"quotas"`
	StorageUsed      int64            `json:"storageUsed"`
	MailStorageUsed  int64            `json:"mailStorageUsed"`
	Status           store.UserStatus `json:"status"`
	CreatedAt        int64            `json:"createdAt"`
	LastLoginAt      int64            `json:"lastLoginAt"`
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
		NeedsSetup:        cnt == 0,
		SiteName:          rt.Site.Name,
		SystemMode:        rt.Site.SystemMode,
		MailEnabled:       rt.MailEnabled(),
		RegisterMode:      rt.Auth.RegisterMode,
		GuestDownload:     rt.Site.GuestDownload,
		GuestPreview:      rt.Site.GuestPreview,
		DirectLinkEnabled: rt.Site.DirectLinkEnabled,
		APIEnabled:        rt.Site.APIEnabled,
		StorageConfigured: activeCount > 0,
		StorageCount:      len(pools),
	}, nil
}

// SetupAdmin 初始化系统首个管理员账户及站点基础设置。
func (s *Service) SetupAdmin(ctx context.Context, account, password, displayName, siteName, systemMode, ip, ua string) (AuthSessionResult, error) {
	cnt, err := s.DB.CountUsers(ctx)
	if err != nil {
		return AuthSessionResult{}, err
	}
	if cnt > 0 {
		return AuthSessionResult{}, fmt.Errorf("%w: 系统已完成初始化", ErrConflict)
	}
	account = strings.TrimSpace(account)
	if !validAccountRe.MatchString(account) {
		return AuthSessionResult{}, fmt.Errorf("%w: 账号需为 3~40 位字母、数字或 ._-", ErrBadRequest)
	}
	if len(password) < 8 {
		return AuthSessionResult{}, fmt.Errorf("%w: 密码至少 8 位", ErrBadRequest)
	}
	if displayName == "" {
		displayName = account
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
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

	updates := map[settings.Key]string{}
	if strings.TrimSpace(siteName) != "" {
		updates[settings.KeySiteName] = strings.TrimSpace(siteName)
	}
	if systemMode == settings.SystemModeBoth || systemMode == settings.SystemModeFilesOnly {
		updates[settings.KeySiteSystemMode] = systemMode
	}
	if len(updates) > 0 {
		if err := s.Settings.SetMany(ctx, updates, u.ID); err != nil {
			return AuthSessionResult{}, err
		}
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: u.ID, ActorName: u.Account, Action: "system.setup", Target: u.Account, IP: ip,
	})
	return s.issueSession(ctx, u, ip, ua)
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
		if inv.Status != 1 || (inv.ExpiresAt > 0 && inv.ExpiresAt <= now) || (inv.MaxUses > 0 && inv.UsedCount >= inv.MaxUses) {
			return AuthSessionResult{}, fmt.Errorf("%w: 邀请码已失效或次数耗尽", ErrBadRequest)
		}
		if inv.GroupName != "" {
			groupName = inv.GroupName
		}
	}

	account = strings.TrimSpace(account)
	if !validAccountRe.MatchString(account) {
		return AuthSessionResult{}, fmt.Errorf("%w: 账号需为 3~40 位字母、数字或 ._-", ErrBadRequest)
	}
	if len(password) < 8 {
		return AuthSessionResult{}, fmt.Errorf("%w: 密码至少 8 位", ErrBadRequest)
	}
	if displayName == "" {
		displayName = account
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return AuthSessionResult{}, err
	}
	u, err := s.DB.CreateUser(ctx, store.User{
		Account: account, DisplayName: displayName, PasswordHash: hash,
		GroupName: groupName, Status: store.UserEnabled,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return AuthSessionResult{}, fmt.Errorf("%w: 账号已存在", ErrConflict)
		}
		return AuthSessionResult{}, err
	}
	if inv.ID > 0 {
		_ = s.DB.ConsumeInviteCode(ctx, inv.ID, u.ID, time.Now().Unix())
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: u.ID, ActorName: u.Account, Action: "user.register", Target: u.Account, IP: ip,
	})
	return s.issueSession(ctx, u, ip, ua)
}

func (s *Service) Login(ctx context.Context, account, password, ip, ua string) (AuthSessionResult, error) {
	account = strings.TrimSpace(account)
	key := strings.ToLower(account) + "|" + ip
	now := time.Now()
	if wait := s.Throttle.Check(key, now); wait > 0 {
		return AuthSessionResult{}, fmt.Errorf("%w: 请 %d 秒后再试", ErrTooManyRequests, int(wait.Seconds())+1)
	}
	u, err := s.DB.GetUserByAccount(ctx, account)
	if err != nil || !auth.VerifyPassword(u.PasswordHash, password) {
		s.Throttle.RecordFailure(key, now)
		return AuthSessionResult{}, ErrUnauthorized
	}
	if u.Status != store.UserEnabled {
		return AuthSessionResult{}, fmt.Errorf("%w: 账号已被禁用", ErrForbidden)
	}
	s.Throttle.Reset(key)
	u.LastLoginAt = time.Now().Unix()
	_ = s.DB.UpdateUser(ctx, u)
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

	if strings.HasPrefix(token, auth.APIKeyPrefix) {
		rt := s.Settings.Runtime(ctx)
		if !rt.Site.APIEnabled {
			return Principal{}, fmt.Errorf("%w: 站点未启用 API Key", ErrForbidden)
		}
		ak, err := s.DB.GetAPIKeyByHash(ctx, auth.HashToken(token))
		if err != nil {
			return Principal{}, ErrUnauthorized
		}
		if ak.ExpiresAt > 0 && ak.ExpiresAt <= time.Now().Unix() {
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
		_ = s.DB.TouchAPIKey(ctx, ak.ID, time.Now().Unix())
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
	_ = s.DB.TouchSession(ctx, sess.TokenHash, time.Now().Unix())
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
	used, _ := s.DB.UserStorageUsed(ctx, u.ID)
	mailUsed, _ := s.DB.UserMailStorageUsed(ctx, u.ID)
	return PublicUserView{
		ID:               u.ID,
		Account:          u.Account,
		DisplayName:      u.DisplayName,
		GroupName:        u.GroupName,
		Permissions:      g.Permissions,
		PermissionExt:    g.PermissionExt,
		DefaultStorageID: g.DefaultStorageID,
		Quotas:           q,
		StorageUsed:      used,
		MailStorageUsed:  mailUsed,
		Status:           u.Status,
		CreatedAt:        u.CreatedAt,
		LastLoginAt:      u.LastLoginAt,
	}, nil
}

func (s *Service) UpdateProfile(ctx context.Context, p Principal, displayName string) (PublicUserView, error) {
	if p.IsGuest {
		return PublicUserView{}, ErrUnauthorized
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" || len(displayName) > 64 {
		return PublicUserView{}, fmt.Errorf("%w: 昵称长度需为 1~64", ErrBadRequest)
	}
	p.User.DisplayName = displayName
	if err := s.DB.UpdateUser(ctx, p.User); err != nil {
		return PublicUserView{}, err
	}
	return s.BuildUserView(ctx, p.User)
}

func (s *Service) ChangePassword(ctx context.Context, p Principal, oldPass, newPass string) error {
	if p.IsGuest {
		return ErrUnauthorized
	}
	if !auth.VerifyPassword(p.User.PasswordHash, oldPass) {
		return fmt.Errorf("%w: 原密码不正确", ErrBadRequest)
	}
	if len(newPass) < 8 {
		return fmt.Errorf("%w: 新密码至少 8 位", ErrBadRequest)
	}
	hash, err := auth.HashPassword(newPass)
	if err != nil {
		return err
	}
	p.User.PasswordHash = hash
	if err := s.DB.UpdateUser(ctx, p.User); err != nil {
		return err
	}
	return s.DB.DeleteUserSessions(ctx, p.User.ID)
}
