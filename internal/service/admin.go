package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/smtpd"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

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

func (s *Service) CreateAPIKey(ctx context.Context, p Principal, name string, scopes []string, workspace string, ttlSec *int64) (store.APIKey, string, error) {
	if p.IsGuest {
		return store.APIKey{}, "", ErrUnauthorized
	}
	if p.APIKeyID != "" {
		return store.APIKey{}, "", ErrForbidden
	}
	if err := p.requirePerm(perm.API); err != nil {
		return store.APIKey{}, "", err
	}
	if !s.Settings.Runtime(ctx).Site.APIEnabled {
		return store.APIKey{}, "", ErrDisabled
	}
	if ttlSec != nil && *ttlSec <= 0 {
		return store.APIKey{}, "", fmt.Errorf("%w: ttlSec 必须大于 0（永不过期请留空）", ErrBadRequest)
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
	var exp *int64
	if ttlSec != nil {
		exp = store.Int64Ptr(time.Now().Unix() + *ttlSec)
	}
	normScopes, err := auth.NormalizeScopes(scopes)
	if err != nil {
		return store.APIKey{}, "", fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	k, err := s.DB.CreateAPIKey(ctx, store.APIKey{
		UserID: p.User.ID, Name: name, KeyPrefix: prefix, KeyHash: hash,
		Scopes: normScopes, Workspace: wsNorm, ExpiresAt: exp,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return store.APIKey{}, "", ErrConflict
		}
		return store.APIKey{}, "", err
	}
	return k, raw, nil
}

func (s *Service) UpdateAPIKey(ctx context.Context, p Principal, id string, name *string, scopes *[]string) (store.APIKey, error) {
	if p.IsGuest {
		return store.APIKey{}, ErrUnauthorized
	}
	if p.APIKeyID != "" {
		return store.APIKey{}, ErrForbidden
	}
	if err := p.requirePerm(perm.API); err != nil {
		return store.APIKey{}, err
	}
	if !s.Settings.Runtime(ctx).Site.APIEnabled {
		return store.APIKey{}, ErrDisabled
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return store.APIKey{}, ErrNotFound
	}
	cur, err := s.DB.GetAPIKeyByID(ctx, p.User.ID, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.APIKey{}, ErrNotFound
		}
		return store.APIKey{}, err
	}
	nextName := cur.Name
	if name != nil {
		trimmed := strings.TrimSpace(*name)
		if trimmed == "" {
			return store.APIKey{}, fmt.Errorf("%w: API Key 名称不能为空", ErrBadRequest)
		}
		nextName = trimmed
	}
	nextScopes := cur.Scopes
	if scopes != nil {
		normScopes, err := auth.NormalizeScopes(*scopes)
		if err != nil {
			return store.APIKey{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
		}
		nextScopes = normScopes
	}
	updated, err := s.DB.UpdateAPIKey(ctx, p.User.ID, id, nextName, nextScopes)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.APIKey{}, ErrNotFound
		}
		return store.APIKey{}, err
	}
	return updated, nil
}

// CheckCanManageGroup 按「用户组级别 + 后台管理权限防提权」判断操作者是否可管理目标用户组。
//
// 规则：
//   - 顶层系统管理员组（admin）可管理所有用户组（不受普通业务权限位差异限制）。
//   - 非顶层委托管理员仅可管理级别严格低于自身（target.Priority < actor.Priority）的用户组，
//     且目标组的后台管理权限（perm.AdminAll）不得超出操作者自身已持有的后台管理权限。
func CheckCanManageGroup(actor, target store.UserGroup) error {
	if actor.Name == perm.GroupAdmin {
		return nil
	}
	if target.Priority >= actor.Priority {
		return fmt.Errorf("%w: 无权操作同级或更高级别的用户组", ErrForbidden)
	}
	if !perm.CanGrantAdminPerms(actor.Permissions, target.Permissions) {
		return fmt.Errorf("%w: 该用户组包含你未持有的管理权限，无法操作", ErrForbidden)
	}
	return nil
}

func (s *Service) AdminCreateUser(ctx context.Context, admin Principal, account, password, displayName, groupName string) (PublicUserView, error) {
	if err := admin.requirePerm(perm.AdminUsers); err != nil {
		return PublicUserView{}, err
	}
	account = strings.TrimSpace(account)
	if err := validateAccount(account); err != nil {
		return PublicUserView{}, err
	}
	groupName = strings.TrimSpace(groupName)
	if groupName == "" {
		groupName = perm.GroupNormal
	}
	if groupName == perm.GroupGuest {
		return PublicUserView{}, fmt.Errorf("%w: 访客组仅限未登录访问，不可分配给账号", ErrBadRequest)
	}
	g, err := s.DB.GetUserGroup(ctx, groupName)
	if err != nil {
		return PublicUserView{}, fmt.Errorf("%w: 用户组不存在", ErrBadRequest)
	}
	if err := CheckCanManageGroup(admin.Group, g); err != nil {
		return PublicUserView{}, err
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = account
	}
	hash, err := hashUserPassword(password)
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
	curGroup, err := s.DB.GetUserGroup(ctx, u.GroupName)
	if err != nil {
		return PublicUserView{}, err
	}
	isSelf := u.ID == admin.User.ID
	if isSelf {
		if admin.Group.Name != perm.GroupAdmin {
			return PublicUserView{}, fmt.Errorf("%w: 无权操作同级或更高级别的用户", ErrForbidden)
		}
	} else {
		if err := CheckCanManageGroup(admin.Group, curGroup); err != nil {
			return PublicUserView{}, err
		}
	}
	if displayName != nil {
		dn := strings.TrimSpace(*displayName)
		if dn == "" || utf8.RuneCountInString(dn) > 64 {
			return PublicUserView{}, fmt.Errorf("%w: 昵称长度需为 1~64", ErrBadRequest)
		}
		u.DisplayName = dn
	}
	if groupName != nil && strings.TrimSpace(*groupName) != "" {
		targetName := strings.TrimSpace(*groupName)
		if isSelf && targetName != u.GroupName {
			return PublicUserView{}, fmt.Errorf("%w: 不可修改当前登录账号的用户组", ErrBadRequest)
		}
		if targetName == perm.GroupGuest {
			return PublicUserView{}, fmt.Errorf("%w: 访客组仅限未登录访问，不可分配给账号", ErrBadRequest)
		}
		targetGroup, err := s.DB.GetUserGroup(ctx, targetName)
		if err != nil {
			return PublicUserView{}, ErrBadRequest
		}
		if err := CheckCanManageGroup(admin.Group, targetGroup); err != nil {
			return PublicUserView{}, err
		}
		u.GroupName = targetName
	}
	var shouldRevokeSessions bool
	if status != nil {
		if *status != store.UserEnabled && *status != store.UserDisabled {
			return PublicUserView{}, fmt.Errorf("%w: 非法用户状态", ErrBadRequest)
		}
		if isSelf && *status == store.UserDisabled {
			return PublicUserView{}, fmt.Errorf("%w: 不可禁用当前登录的账号", ErrBadRequest)
		}
		u.Status = *status
		if *status == store.UserDisabled {
			shouldRevokeSessions = true
		}
	}
	if newPassword != nil && *newPassword != "" {
		hash, err := hashUserPassword(*newPassword)
		if err != nil {
			return PublicUserView{}, err
		}
		u.PasswordHash = hash
		shouldRevokeSessions = true
	}
	if err := s.DB.UpdateUser(ctx, u); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return PublicUserView{}, ErrNotFound
		}
		return PublicUserView{}, err
	}
	if shouldRevokeSessions {
		_ = s.DB.DeleteUserSessions(ctx, u.ID)
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "admin.user.update", Target: u.Account, IP: admin.IP,
	})
	return s.BuildUserView(ctx, u)
}

type GroupWithQuotas struct {
	store.UserGroup
	Quotas map[string]*int64 `json:"quotas"`
}

func (s *Service) AdminListGroups(ctx context.Context) ([]GroupWithQuotas, error) {
	gs, err := s.DB.ListUserGroups(ctx)
	if err != nil {
		return nil, err
	}
	quotasByGroup, err := s.DB.ListAllGroupQuotas(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]GroupWithQuotas, 0, len(gs))
	for _, g := range gs {
		q := quotasByGroup[g.Name]
		if q == nil {
			q = map[string]*int64{}
		}
		out = append(out, GroupWithQuotas{UserGroup: g, Quotas: q})
	}
	return out, nil
}

func (s *Service) AdminUpsertGroup(ctx context.Context, admin Principal, req GroupWithQuotas) error {
	if err := admin.requirePerm(perm.AdminGroups); err != nil {
		return err
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len(req.Name) > 64 {
		return ErrBadRequest
	}
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	if req.DisplayName == "" {
		req.DisplayName = req.Name
	}
	if utf8.RuneCountInString(req.DisplayName) > 64 {
		return fmt.Errorf("%w: 显示名称不能超过 64 个字符", ErrBadRequest)
	}
	req.Permissions &= int64(perm.All)

	switch req.Name {
	case perm.GroupAdmin:
		if admin.Group.Name != perm.GroupAdmin {
			return fmt.Errorf("%w: 仅管理员组可编辑此配置", ErrForbidden)
		}
		if req.Priority != perm.LevelAdmin {
			return fmt.Errorf("%w: 管理员组级别固定为 %d，不可调整", ErrBadRequest, perm.LevelAdmin)
		}
		if perm.AdminBits(req.Permissions) != int64(perm.AdminAll) {
			return fmt.Errorf("%w: 系统管理员不可取消管理权限", ErrBadRequest)
		}
	case perm.GroupGuest:
		if existing, err := s.DB.GetUserGroup(ctx, req.Name); err == nil {
			if err := CheckCanManageGroup(admin.Group, existing); err != nil {
				return err
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if req.Priority != perm.LevelGuest {
			return fmt.Errorf("%w: 访客组级别固定为 %d，不可调整", ErrBadRequest, perm.LevelGuest)
		}
		if perm.AdminBits(req.Permissions) != 0 {
			return fmt.Errorf("%w: 访客组不可开启管理权限", ErrBadRequest)
		}
	default:
		if req.Priority < perm.LevelMinCustom || req.Priority > perm.LevelMaxCustom {
			return fmt.Errorf("%w: 用户组级别需在 %d～%d 之间（%d 为访客，%d 为管理员）",
				ErrBadRequest, perm.LevelMinCustom, perm.LevelMaxCustom, perm.LevelGuest, perm.LevelAdmin)
		}
		if existing, err := s.DB.GetUserGroup(ctx, req.Name); err == nil {
			if err := CheckCanManageGroup(admin.Group, existing); err != nil {
				return err
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if admin.Group.Name != perm.GroupAdmin {
			if req.Priority >= admin.Group.Priority {
				return fmt.Errorf("%w: 用户组级别须低于当前所在组（当前 %d）", ErrForbidden, admin.Group.Priority)
			}
			if !perm.CanGrantAdminPerms(admin.Group.Permissions, req.Permissions) {
				return fmt.Errorf("%w: 不能分配自身未持有的管理权限", ErrForbidden)
			}
		}
	}

	for metric, limit := range req.Quotas {
		switch metric {
		case "storage", "traffic_daily", "traffic_monthly", "direct_traffic_monthly", "mail_storage":
		default:
			return fmt.Errorf("%w: 不支持的配额项 %q", ErrBadRequest, metric)
		}
		if limit != nil && *limit < 0 {
			return fmt.Errorf("%w: 配额 %s 不能为负数（不限制请传 null）", ErrBadRequest, metric)
		}
	}
	if req.DefaultStorageID != "" {
		if _, err := s.Storage.Get(req.DefaultStorageID); err != nil {
			return fmt.Errorf("%w: 指定的默认存储池不存在", ErrBadRequest)
		}
	}
	if err := s.DB.UpsertUserGroupWithQuotas(ctx, req.UserGroup, req.Quotas); err != nil {
		return err
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "admin.group.upsert", Target: req.Name, IP: admin.IP,
	})
	return nil
}

func (s *Service) AdminDeleteGroup(ctx context.Context, admin Principal, name string) error {
	if err := admin.requirePerm(perm.AdminGroups); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return ErrBadRequest
	}
	if perm.IsBuiltinGroup(name) {
		return fmt.Errorf("%w: 预设用户组不可删除", ErrConflict)
	}
	existing, err := s.DB.GetUserGroup(ctx, name)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if err := CheckCanManageGroup(admin.Group, existing); err != nil {
		return err
	}
	if err := s.DB.DeleteUserGroup(ctx, name); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return ErrConflict
		}
		return err
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "admin.group.delete", Target: name, IP: admin.IP,
	})
	return nil
}

type AdminPurgeAllResult struct {
	Purged          int64 `json:"purged"`
	Failed          int64 `json:"failed"`
	FreedPlainBytes int64 `json:"freedPlainBytes"`
	FreedWireBytes  int64 `json:"freedWireBytes"`
}

func (s *Service) deleteClaimedPhysicalObject(ctx context.Context, claimed store.File) error {
	managed, err := s.Storage.Get(claimed.StorageID)
	if err != nil {
		_ = s.DB.RevertClaimedPurge(ctx, claimed.Checksum, claimed.Status, claimed.ArchivePurgeAt)
		return ErrNoStorage
	}
	s.removeSyncLocalAndJob(ctx, claimed.Checksum)
	if derr := deleteFileObject(ctx, managed.Store, claimed); derr != nil && !errors.Is(derr, storage.ErrNotFound) {
		_ = s.DB.RevertClaimedPurge(ctx, claimed.Checksum, claimed.Status, claimed.ArchivePurgeAt)
		return derr
	}
	return nil
}

// AdminPurgePhysicalFile 物理删除底层存储对象并将 files 标记为已清理。
func (s *Service) AdminPurgePhysicalFile(ctx context.Context, admin Principal, checksum string) error {
	if err := admin.requirePerm(perm.AdminFiles); err != nil {
		return err
	}
	f, err := s.DB.ClaimFileForPurge(ctx, checksum, false)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("%w: 文件仍被引用（含用户回收站）或正在上传中，暂不可删除", ErrConflict)
		}
		return err
	}
	if err := s.deleteClaimedPhysicalObject(ctx, f); err != nil {
		return err
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID: admin.User.ID, ActorName: admin.User.Account,
		Action: "admin.file.purge", Target: checksum, IP: admin.IP,
	})
	return nil
}

// AdminPurgeAllSystemArchive 一键彻底删除当前系统级回收站（FileArchive）中的全部物理文件。
func (s *Service) AdminPurgeAllSystemArchive(ctx context.Context, admin Principal) (AdminPurgeAllResult, error) {
	if err := admin.requirePerm(perm.AdminFiles); err != nil {
		return AdminPurgeAllResult{}, err
	}
	var out AdminPurgeAllResult
	attempted := make(map[string]struct{})
	const batchLimit = 200
	for {
		batch, err := s.DB.ListSystemArchiveFilesForPurge(ctx, batchLimit, int(out.Failed))
		if err != nil {
			return out, err
		}
		if len(batch) == 0 {
			break
		}
		progressed := false
		for _, f := range batch {
			if _, seen := attempted[f.Checksum]; seen {
				continue
			}
			attempted[f.Checksum] = struct{}{}
			progressed = true

			claimed, cerr := s.DB.ClaimFileForPurge(ctx, f.Checksum, true)
			if cerr != nil {
				continue
			}
			if derr := s.deleteClaimedPhysicalObject(ctx, claimed); derr != nil {
				log.Printf("[WARN] 清空系统回收站删除物理对象 %s 失败: %v", claimed.ObjectKey, derr)
				out.Failed++
				continue
			}
			out.Purged++
			out.FreedPlainBytes += claimed.SizePlain
			out.FreedWireBytes += claimed.SizeWire
		}
		if !progressed {
			break
		}
	}
	s.DB.WriteAuditLog(ctx, store.AuditLog{
		ActorID:   admin.User.ID,
		ActorName: admin.User.Account,
		Action:    "admin.file.purge_all",
		Target:    "system_archive",
		Detail:    fmt.Sprintf("purged=%d failed=%d plainBytes=%d wireBytes=%d", out.Purged, out.Failed, out.FreedPlainBytes, out.FreedWireBytes),
		IP:        admin.IP,
	})
	return out, nil
}

// RunMaintenanceTick 后台周期任务：清理过期会话、上传任务、下载票据、到期归档对象和到期邮件。
func (s *Service) RunMaintenanceTick(ctx context.Context) {
	if objects, err := s.DB.ListRetiredObjects(ctx, time.Now(), 100); err == nil {
		for _, object := range objects {
			s.cleanRetiredObject(ctx, object)
		}
	}
	now := time.Now().Unix()
	rt := s.Settings.Runtime(ctx)

	_, _ = s.DB.PurgeExpiredSessions(ctx, now)
	_, _ = s.DB.PurgeExpiredTickets(ctx, now)
	_, _ = s.DB.PurgeFinishedUploadTasks(ctx, now-86400, 500)
	_, _ = s.DB.PurgeExpiredArchiveBatches(ctx, now, rt.Archive.SystemPurgeDays)

	var activePoolIDs []string
	for _, cfg := range s.Storage.List() {
		if cfg.Status != storage.StatusDisabled {
			activePoolIDs = append(activePoolIDs, cfg.ID)
		}
	}
	if expiredUps, err := s.DB.ListExpiredUploadTasks(ctx, now, activePoolIDs, 50); err == nil {
		for _, up := range expiredUps {
			m, e := s.Storage.Get(up.StorageID)
			if e != nil {
				continue
			}
			claimed, cerr := s.DB.ClaimExpiredUploadTask(ctx, up.ID)
			if cerr != nil {
				continue
			}
			cleanOK := true
			if claimed.CacheDir != "" {
				cleanupCacheStaging(claimed)
			} else {
				if claimed.UploadID != "" && !claimed.HasStoredParts() {
					if aerr := m.Store.AbortMultipart(ctx, claimed.ObjectKey, claimed.UploadID); aerr != nil && !errors.Is(aerr, storage.ErrNotFound) {
						cleanOK = false
					}
				}
				if derr := deleteUploadObject(ctx, m.Store, claimed); derr != nil && !errors.Is(derr, storage.ErrNotFound) {
					cleanOK = false
				}
			}
			if cleanOK {
				_ = s.DB.DeleteUploadTask(ctx, claimed.ID)
			}
		}
	}

	_, _ = s.DB.PurgeDueMailboxes(ctx, now, rt.Archive.SystemPurgeDays)
	s.PurgeDueSystemTrashedMails(ctx, now)
	_, _ = s.DB.PurgeOldMailInboundLogs(ctx, now-30*86400)
	s.cleanupStaleMailTempFiles(now - 3600)

	if dueFiles, err := s.DB.ListPurgeDueFiles(ctx, now, 100); err == nil {
		for _, f := range dueFiles {
			claimed, cerr := s.DB.ClaimFileForPurge(ctx, f.Checksum, true)
			if cerr != nil {
				continue
			}
			m, e := s.Storage.Get(claimed.StorageID)
			if e != nil {
				_ = s.DB.RevertClaimedPurge(ctx, claimed.Checksum, claimed.Status, claimed.ArchivePurgeAt)
				continue
			}
			s.removeSyncLocalAndJob(ctx, claimed.Checksum)
			if derr := deleteFileObject(ctx, m.Store, claimed); derr != nil && !errors.Is(derr, storage.ErrNotFound) {
				log.Printf("[WARN] 清理物理对象 %s 失败: %v", claimed.ObjectKey, derr)
				_ = s.DB.RevertClaimedPurge(ctx, claimed.Checksum, claimed.Status, claimed.ArchivePurgeAt)
			}
		}
	}

	_, _ = s.DB.PurgeFinishedCloudDownloadTasks(ctx, now-int64(cloudDownloadRetention/time.Second))
	s.cleanupStaleCloudDownloadTempFiles(now - 3600)
}

func (s *Service) cleanupStaleMailTempFiles(cutoffUnix int64) {
	cutoff := time.Unix(cutoffUnix, 0)
	prunePrefix := func(dir, prefix string) {
		if dir == "" {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, ent := range entries {
			if !strings.HasPrefix(ent.Name(), prefix) {
				continue
			}
			info, ierr := ent.Info()
			if ierr != nil || info.ModTime().After(cutoff) {
				continue
			}
			_ = os.RemoveAll(filepath.Join(dir, ent.Name()))
		}
	}
	prunePrefix(s.TempDir, "mail-")
	prunePrefix(s.SMTPTempDir, "smtpd-")
}
