package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/smtpd"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/xph"
)

func xphSeekWhole(ctx context.Context, managed *storage.ManagedStore, key string, hdr xph.Header, dek []byte, sizePlain int64) (io.ReadCloser, error) {
	return xph.DecryptSeek(ctx, func(octx context.Context, off, ln int64) (io.ReadCloser, error) {
		rc, _, e := managed.Store.OpenRange(octx, key, off, ln)
		return rc, e
	}, hdr, dek, 0, sizePlain)
}

func (s *Service) ReconcileSMTP(ctx context.Context, listenAddr string) error {
	if s.SMTP == nil {
		return nil
	}
	rt := s.Settings.Runtime(ctx)
	return s.SMTP.Reconcile(ctx, smtpd.Desired{
		Enabled:         rt.MailEnabled() && rt.Mail.ReceiveEnabled && listenAddr != "",
		Listen:          listenAddr,
		MaxMessageBytes: rt.Mail.MaxMessageBytes,
	})
}

func (s *Service) CreateAPIKey(ctx context.Context, p Principal, name string, scopes []string, workspace string, ttlSec int64) (store.APIKey, string, error) {
	if p.IsGuest {
		return store.APIKey{}, "", ErrUnauthorized
	}
	if err := p.requirePerm(perm.API); err != nil {
		return store.APIKey{}, "", err
	}
	if !s.Settings.Runtime(ctx).Site.APIEnabled {
		return store.APIKey{}, "", ErrDisabled
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return store.APIKey{}, "", fmt.Errorf("%w: API Key 名称不能为空", ErrBadRequest)
	}
	if workspace == "" {
		workspace = "/"
	}
	wsNorm, err := p.resolveWorkspacePath(workspace)
	if err != nil {
		return store.APIKey{}, "", err
	}
	raw, prefix, hash, err := auth.GenerateAPIKey()
	if err != nil {
		return store.APIKey{}, "", err
	}
	exp := int64(0)
	if ttlSec > 0 {
		exp = time.Now().Unix() + ttlSec
	}
	normScopes, err := auth.NormalizeScopes(scopes)
	if err != nil {
		return store.APIKey{}, "", fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	k, err := s.DB.CreateAPIKey(ctx, store.APIKey{
		UserID: p.User.ID, Name: name, KeyPrefix: prefix, KeyHash: hash,
		Scopes: normScopes, Workspace: wsNorm, ExpiresAt: exp,
	})
	return k, raw, err
}

func (s *Service) AdminCreateUser(ctx context.Context, admin Principal, account, password, displayName, groupName string) (PublicUserView, error) {
	if err := admin.requirePerm(perm.AdminUsers); err != nil {
		return PublicUserView{}, err
	}
	account = strings.TrimSpace(account)
	if !validAccountRe.MatchString(account) || len(password) < 8 {
		return PublicUserView{}, ErrBadRequest
	}
	if groupName == "" {
		groupName = perm.GroupNormal
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return PublicUserView{}, err
	}
	u, err := s.DB.CreateUser(ctx, store.User{
		Account: account, DisplayName: displayName, PasswordHash: hash,
		GroupName: groupName, Status: store.UserEnabled,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return PublicUserView{}, ErrConflict
		}
		return PublicUserView{}, err
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "admin.user.create", Target: u.Account, IP: admin.IP,
	})
	return s.BuildUserView(ctx, u)
}

func (s *Service) AdminUpdateUser(ctx context.Context, admin Principal, userID int64, displayName, groupName *string, status *store.UserStatus, newPassword *string) (PublicUserView, error) {
	if err := admin.requirePerm(perm.AdminUsers); err != nil {
		return PublicUserView{}, err
	}
	u, err := s.DB.GetUserByID(ctx, userID)
	if err != nil {
		return PublicUserView{}, ErrNotFound
	}
	if displayName != nil {
		u.DisplayName = strings.TrimSpace(*displayName)
	}
	if groupName != nil && *groupName != "" {
		if _, err := s.DB.GetUserGroup(ctx, *groupName); err != nil {
			return PublicUserView{}, ErrBadRequest
		}
		u.GroupName = *groupName
	}
	if status != nil {
		u.Status = *status
		if *status == store.UserDisabled {
			_ = s.DB.DeleteUserSessions(ctx, u.ID)
		}
	}
	if newPassword != nil && *newPassword != "" {
		if len(*newPassword) < 8 {
			return PublicUserView{}, ErrBadRequest
		}
		hash, err := auth.HashPassword(*newPassword)
		if err != nil {
			return PublicUserView{}, err
		}
		u.PasswordHash = hash
	}
	if err := s.DB.UpdateUser(ctx, u); err != nil {
		return PublicUserView{}, err
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "admin.user.update", Target: u.Account, IP: admin.IP,
	})
	return s.BuildUserView(ctx, u)
}

type GroupWithQuotas struct {
	store.UserGroup
	Quotas map[string]int64 `json:"quotas"`
}

func (s *Service) AdminListGroups(ctx context.Context) ([]GroupWithQuotas, error) {
	gs, err := s.DB.ListUserGroups(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]GroupWithQuotas, 0, len(gs))
	for _, g := range gs {
		q, _ := s.DB.GetGroupQuotas(ctx, g.Name)
		out = append(out, GroupWithQuotas{UserGroup: g, Quotas: q})
	}
	return out, nil
}

func (s *Service) AdminUpsertGroup(ctx context.Context, admin Principal, req GroupWithQuotas) error {
	if err := admin.requirePerm(perm.AdminGroups); err != nil {
		return err
	}
	if strings.TrimSpace(req.Name) == "" {
		return ErrBadRequest
	}
	if req.DefaultStorageID != "" {
		if _, err := s.Storage.Get(req.DefaultStorageID); err != nil {
			return fmt.Errorf("%w: 指定的默认存储池不存在", ErrBadRequest)
		}
	}
	if err := s.DB.UpsertUserGroup(ctx, req.UserGroup); err != nil {
		return err
	}
	if len(req.Quotas) > 0 {
		if err := s.DB.SetGroupQuotas(ctx, req.Name, req.Quotas); err != nil {
			return err
		}
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "admin.group.upsert", Target: req.Name, IP: admin.IP,
	})
	return nil
}

// AdminPurgePhysicalFile 物理删除底层存储对象并将 files 标记为已清理。
func (s *Service) AdminPurgePhysicalFile(ctx context.Context, admin Principal, checksum string) error {
	if err := admin.requirePerm(perm.AdminFiles); err != nil {
		return err
	}
	f, err := s.DB.GetFile(ctx, checksum)
	if err != nil {
		return ErrNotFound
	}
	if f.RefCount > 0 {
		return fmt.Errorf("%w: 文件仍有活动引用 (%d)", ErrConflict, f.RefCount)
	}
	if managed, err := s.Storage.Get(f.StorageID); err == nil {
		_ = managed.Store.Delete(ctx, f.ObjectKey)
	}
	if err := s.DB.UpdateFileStatus(ctx, f.Checksum, store.FilePurged, "admin purged", admin.User.ID); err != nil {
		return err
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "admin.file.purge", Target: checksum, IP: admin.IP,
	})
	return nil
}

// RunMaintenanceTick 后台周期任务：清理过期会话、上传任务、下载票据、到期归档对象和到期邮件。
func (s *Service) RunMaintenanceTick(ctx context.Context) {
	now := time.Now().Unix()
	rt := s.Settings.Runtime(ctx)

	_, _ = s.DB.PurgeExpiredSessions(ctx, now)
	_, _ = s.DB.PurgeExpiredTickets(ctx, now)

	if expiredUps, err := s.DB.ListExpiredUploadTasks(ctx, now, 50); err == nil {
		for _, up := range expiredUps {
			if m, e := s.Storage.Get(up.StorageID); e == nil {
				if up.UploadID != "" {
					_ = m.Store.AbortMultipart(ctx, up.ObjectKey, up.UploadID)
				}
				_ = m.Store.Delete(ctx, up.ObjectKey)
			}
			_ = s.DB.DeleteUploadTask(ctx, up.ID)
		}
	}

	_, _ = s.DB.PurgeDueMailboxes(ctx, now, rt.Archive.RetentionDays)

	if dueFiles, err := s.DB.ListPurgeDueFiles(ctx, now, 100); err == nil {
		for _, f := range dueFiles {
			if m, e := s.Storage.Get(f.StorageID); e == nil {
				_ = m.Store.Delete(ctx, f.ObjectKey)
			}
			_ = s.DB.UpdateFileStatus(ctx, f.Checksum, store.FilePurged, "archive expired", 0)
		}
	}
}
