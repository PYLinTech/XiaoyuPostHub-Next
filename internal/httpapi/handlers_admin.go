package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

type optionalInt64 struct {
	Set bool
	Val *int64
}

func (o *optionalInt64) UnmarshalJSON(data []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		o.Val = nil
		return nil
	}
	var v int64
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	o.Val = &v
	return nil
}

func isValidMailDomain(d string) bool {
	if len(d) == 0 || len(d) > 253 || !strings.Contains(d, ".") {
		return false
	}
	labels := strings.Split(d, ".")
	for _, lbl := range labels {
		if len(lbl) == 0 || len(lbl) > 63 {
			return false
		}
		if lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return false
		}
		for i := 0; i < len(lbl); i++ {
			c := lbl[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return false
			}
		}
	}
	return true
}

// Multi-Storage Admin Endpoints

func (s *Server) handleAdminListObjectProviders(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminStorage); !ok {
		return
	}
	writeJSON(w, http.StatusOK, storage.ListObjectProviders())
}

func (s *Server) handleAdminListStorages(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminStorage); !ok {
		return
	}
	pools, err := s.svc.ListStoragePools(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pools)
}

func (s *Server) handleAdminCreateStorage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminStorage)
	if !ok {
		return
	}
	var req struct {
		storage.BackendConfig
		Verify bool `json:"verify"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	view, err := s.svc.CreateStoragePool(r.Context(), p, req.BackendConfig, req.Verify)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleAdminUpdateStorage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminStorage)
	if !ok {
		return
	}
	var cfg storage.BackendConfig
	if err := decodeJSON(w, r, &cfg); err != nil {
		writeErr(w, err)
		return
	}
	view, err := s.svc.UpdateStoragePool(r.Context(), p, r.PathValue("id"), cfg)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleAdminSetDefaultStorage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminStorage)
	if !ok {
		return
	}
	if err := s.svc.SetDefaultStoragePool(r.Context(), p, r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"default": true})
}

func (s *Server) handleAdminDeleteStorage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminStorage)
	if !ok {
		return
	}
	if err := s.svc.DeleteStoragePool(r.Context(), p, r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleAdminProbeStorage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminStorage); !ok {
		return
	}
	id := r.PathValue("id")
	var inlineCfg *storage.BackendConfig
	var raw json.RawMessage
	if err := decodeOptionalJSON(w, r, &raw); err != nil {
		writeErr(w, err)
		return
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var cfg storage.BackendConfig
		if err := json.Unmarshal(trimmed, &cfg); err != nil {
			writeErr(w, service.ErrBadRequest)
			return
		}
		inlineCfg = &cfg
	}
	res, err := s.svc.ProbeStoragePool(r.Context(), id, inlineCfg)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAdminGetUploadCache(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAnyAdminPerm(w, r, perm.AdminSystem, perm.AdminStorage)
	if !ok {
		return
	}
	view, err := s.svc.AdminGetUploadCacheStatus(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleAdminUpdateUploadCache(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAnyAdminPerm(w, r, perm.AdminSystem, perm.AdminStorage)
	if !ok {
		return
	}
	var req struct {
		Enabled  bool   `json:"enabled"`
		Dir      string `json:"dir"`
		MaxBytes int64  `json:"maxBytes"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	view, err := s.svc.AdminUpdateUploadCache(r.Context(), p, req.Enabled, req.Dir, req.MaxBytes)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleAdminRetryUploadCache(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAnyAdminPerm(w, r, perm.AdminSystem, perm.AdminStorage)
	if !ok {
		return
	}
	retried, status, err := s.svc.AdminRetryUploadCacheSync(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"retried": retried,
		"status":  status,
	})
}

// Overview / Users / Groups / Files / Archive / Invites / Announcements / Mail / Traffic / Audit / Settings / DB

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminSystem); !ok {
		return
	}
	ov, err := s.svc.DB.GetOverviewStats(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	rt := s.svc.Settings.Runtime(r.Context())
	dbStats, _ := s.svc.DB.Stats(r.Context())
	ov.Runtime = &store.OverviewRuntime{
		StartedAt:          s.startedAt,
		DBBytes:            dbStats.SizeBytes,
		WALBytes:           dbStats.WALBytes,
		SiteMode:           rt.Site.SystemMode,
		RegisterMode:       rt.Auth.RegisterMode,
		DirectLinkEnabled:  rt.Site.DirectLinkEnabled,
		APIEnabled:         rt.Site.APIEnabled,
		MailReceiveEnabled: rt.Mail.ReceiveEnabled,
		GuestDownload:      rt.Site.GuestDownload,
		GuestPreview:       rt.Site.GuestPreview,
	}
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminUsers); !ok {
		return
	}
	q := r.URL.Query()
	limit := clampLimit(q.Get("limit"), 50, 200)
	offset := clampOffset(q.Get("offset"))
	users, total, err := s.svc.DB.ListUsers(r.Context(), q.Get("q"), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	userIDs := make([]int64, len(users))
	for i, u := range users {
		userIDs[i] = u.ID
	}
	storageUsedMap, err := s.svc.DB.UsersStorageUsed(r.Context(), userIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	mailUsedMap, err := s.svc.DB.UsersMailStorageUsed(r.Context(), userIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	groups := make(map[string]store.UserGroup)
	quotasMap, err := s.svc.DB.ListAllGroupQuotas(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	views := make([]service.PublicUserView, 0, len(users))
	for _, u := range users {
		g, ok := groups[u.GroupName]
		if !ok {
			var gerr error
			g, gerr = s.svc.DB.GetUserGroup(r.Context(), u.GroupName)
			if gerr != nil {
				writeErr(w, gerr)
				return
			}
			groups[u.GroupName] = g
		}
		views = append(views, service.BuildUserViewWithUsage(u, g, quotasMap[u.GroupName], storageUsedMap[u.ID], mailUsedMap[u.ID]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(views), "total": total})
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminUsers)
	if !ok {
		return
	}
	var req struct {
		Account     string `json:"account"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
		GroupName   string `json:"groupName"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	u, err := s.svc.AdminCreateUser(r.Context(), p, req.Account, req.Password, req.DisplayName, req.GroupName)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminUsers)
	if !ok {
		return
	}
	uid, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || uid <= 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	var req struct {
		DisplayName *string           `json:"displayName"`
		GroupName   *string           `json:"groupName"`
		Status      *store.UserStatus `json:"status"`
		Password    *string           `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	u, err := s.svc.AdminUpdateUser(r.Context(), p, uid, req.DisplayName, req.GroupName, req.Status, req.Password)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleAdminListGroups(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminGroups); !ok {
		return
	}
	items, err := s.svc.AdminListGroups(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(items))
}

func (s *Server) handleAdminUpsertGroup(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminGroups)
	if !ok {
		return
	}
	var req service.GroupWithQuotas
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.Name = strings.TrimSpace(r.PathValue("name"))
	if strings.TrimSpace(req.DisplayName) == "" {
		req.DisplayName = req.Name
	}
	if err := s.svc.AdminUpsertGroup(r.Context(), p, req); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (s *Server) handleAdminDeleteGroup(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminGroups)
	if !ok {
		return
	}
	if err := s.svc.AdminDeleteGroup(r.Context(), p, r.PathValue("name")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleAdminListFiles(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminFiles); !ok {
		return
	}
	q := r.URL.Query()
	status := -1
	if v := q.Get("status"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			writeErr(w, service.ErrBadRequest)
			return
		}
		status = n
	}
	limit := clampLimit(q.Get("limit"), 50, 200)
	offset := clampOffset(q.Get("offset"))
	files, total, err := s.svc.DB.ListFiles(r.Context(), q.Get("storageId"), status, q.Get("q"), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(files), "total": total})
}

func (s *Server) handleAdminUpdateFileStatus(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminFiles)
	if !ok {
		return
	}
	var req struct {
		Status store.FileStatus `json:"status"`
		Reason string           `json:"reason"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Status != store.FileNormal && req.Status != store.FileDisabled {
		writeErr(w, fmt.Errorf("%w: 非法文件状态", service.ErrBadRequest))
		return
	}
	rt := s.svc.Settings.Runtime(r.Context())
	if err := s.svc.DB.UpdateFileStatus(r.Context(), r.PathValue("checksum"), req.Status, req.Reason, p.User.ID, rt.Archive.SystemPurgeDays); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, service.ErrNotFound)
		case errors.Is(err, store.ErrConflict):
			writeErr(w, fmt.Errorf("%w: 系统回收站、上传中或已删除的文件不支持修改状态", service.ErrConflict))
		default:
			writeErr(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true})
}

func (s *Server) handleAdminObjectMigration(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminFiles)
	if !ok {
		return
	}
	status := s.svc.ObjectMigrationStatus()
	if r.Method == http.MethodPost {
		started, err := s.svc.StartObjectMigration(p)
		if err != nil {
			writeErr(w, err)
			return
		}
		status = started
	}
	pending, err := s.svc.DB.CountRetiredObjects(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		service.ObjectMigrationStatus
		PendingCleanup int `json:"pendingCleanup"`
	}{status, pending})
}

func (s *Server) handleAdminPendingObjectMigrations(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminFiles); !ok {
		return
	}
	items, next, err := s.svc.ListPendingObjectMigrations(r.Context(), r.URL.Query().Get("after"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next": next})
}

func (s *Server) handleAdminEmptyFolders(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminFiles)
	if !ok {
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, http.StatusOK, s.svc.ListEmptyFolders(r.Context()))
		return
	}
	var req struct {
		Items []service.EmptyFolderTarget `json:"items"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	out, err := s.svc.CleanEmptyFolders(r.Context(), p, req.Items)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAdminPurgeFile(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminFiles)
	if !ok {
		return
	}
	if err := s.svc.AdminPurgePhysicalFile(r.Context(), p, r.PathValue("checksum")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"purged": true})
}

func (s *Server) handleAdminListArchive(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminFiles); !ok {
		return
	}
	q := r.URL.Query()
	limit := clampLimit(q.Get("limit"), 50, 200)
	offset := clampOffset(q.Get("offset"))
	items, total, totalPlain, totalWire, err := s.svc.DB.ListSystemArchiveFiles(r.Context(), q.Get("q"), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":           nonNilSlice(items),
		"total":           total,
		"totalPlainBytes": totalPlain,
		"totalWireBytes":  totalWire,
	})
}

func (s *Server) handleAdminPurgeAllArchive(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminFiles)
	if !ok {
		return
	}
	res, err := s.svc.AdminPurgeAllSystemArchive(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAdminListInvites(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminInvites); !ok {
		return
	}
	items, err := s.svc.DB.ListInviteCodes(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(items))
}

func (s *Server) handleAdminCreateInvite(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminInvites)
	if !ok {
		return
	}
	var req struct {
		Code         string `json:"code"`
		GroupName    string `json:"groupName"`
		MaxUses      *int   `json:"maxUses"`
		Note         string `json:"note"`
		ExpiresInSec *int64 `json:"expiresInSec"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.MaxUses != nil && *req.MaxUses <= 0 {
		writeErr(w, fmt.Errorf("%w: maxUses 必须大于 0（不限制请留空）", service.ErrBadRequest))
		return
	}
	if req.ExpiresInSec != nil && *req.ExpiresInSec <= 0 {
		writeErr(w, fmt.Errorf("%w: expiresInSec 必须大于 0（永不过期请留空）", service.ErrBadRequest))
		return
	}
	groupName := strings.TrimSpace(req.GroupName)
	if groupName == "" {
		groupName = perm.GroupNormal
	}
	if groupName == perm.GroupGuest {
		writeErr(w, fmt.Errorf("%w: 不可为访客组创建邀请码", service.ErrBadRequest))
		return
	}
	g, err := s.svc.DB.GetUserGroup(r.Context(), groupName)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, fmt.Errorf("%w: 目标用户组不存在", service.ErrBadRequest))
			return
		}
		writeErr(w, err)
		return
	}
	if err := service.CheckCanManageGroup(p.Group, g); err != nil {
		writeErr(w, err)
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		raw, _, genErr := auth.GenerateOpaqueToken(6)
		if genErr != nil {
			writeErr(w, genErr)
			return
		}
		code = "XPH-" + raw
	}
	var exp *int64
	if req.ExpiresInSec != nil {
		exp = store.Int64Ptr(time.Now().Unix() + *req.ExpiresInSec)
	}
	inv, err := s.svc.DB.CreateInviteCode(r.Context(), store.InviteCode{
		Code: code, GroupName: groupName, MaxUses: req.MaxUses,
		Status: 1, Note: req.Note, CreatedBy: p.User.ID, ExpiresAt: exp,
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, service.ErrConflict)
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, inv)
}

func (s *Server) handleAdminUpdateInvite(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminInvites); !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	var req struct {
		Status int `json:"status"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Status != 0 && req.Status != 1 {
		writeErr(w, fmt.Errorf("%w: 非法邀请码状态", service.ErrBadRequest))
		return
	}
	if err := s.svc.DB.UpdateInviteStatus(r.Context(), id, req.Status); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, service.ErrNotFound)
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true})
}

func (s *Server) handleAdminDeleteInvite(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminInvites); !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	if err := s.svc.DB.DeleteInviteCode(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, service.ErrNotFound)
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleAdminListAnnouncements(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminAnnouncements); !ok {
		return
	}
	items, err := s.svc.DB.ListAnnouncementsForUser(r.Context(), 0, true)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(items))
}

func validateAnnouncementFields(kind, audience, body string, status int) error {
	switch kind {
	case "ticker", "announcement", "message":
	default:
		return fmt.Errorf("%w: 非法公告类型", service.ErrBadRequest)
	}
	switch audience {
	case "all", "users":
	default:
		return fmt.Errorf("%w: 非法公告受众", service.ErrBadRequest)
	}
	if strings.TrimSpace(body) == "" {
		return fmt.Errorf("%w: 公告正文不能为空", service.ErrBadRequest)
	}
	if status != 0 && status != 1 {
		return fmt.Errorf("%w: 非法公告状态", service.ErrBadRequest)
	}
	return nil
}

func (s *Server) handleAdminCreateAnnouncement(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminAnnouncements)
	if !ok {
		return
	}
	var raw struct {
		Kind      string  `json:"kind"`
		Audience  string  `json:"audience"`
		Title     string  `json:"title"`
		Body      string  `json:"body"`
		Pinned    bool    `json:"pinned"`
		Status    *int    `json:"status"`
		ExpiresAt *int64  `json:"expiresAt"`
		TargetIDs []int64 `json:"targetUserIds,omitempty"`
	}
	if err := decodeJSON(w, r, &raw); err != nil {
		writeErr(w, err)
		return
	}
	if raw.ExpiresAt != nil && *raw.ExpiresAt <= 0 {
		writeErr(w, fmt.Errorf("%w: expiresAt 必须大于 0（永不过期请留空）", service.ErrBadRequest))
		return
	}
	status := 1
	if raw.Status != nil {
		status = *raw.Status
	}
	if err := validateAnnouncementFields(raw.Kind, raw.Audience, raw.Body, status); err != nil {
		writeErr(w, err)
		return
	}
	targetIDs, err := s.validateAnnouncementTargetUserIDs(r.Context(), raw.TargetIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	req := store.Announcement{
		Kind:      raw.Kind,
		Audience:  raw.Audience,
		Title:     raw.Title,
		Body:      raw.Body,
		Pinned:    raw.Pinned,
		Status:    status,
		CreatedBy: p.User.ID,
		ExpiresAt: raw.ExpiresAt,
		TargetIDs: targetIDs,
	}
	item, err := s.svc.DB.CreateAnnouncement(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleAdminUpdateAnnouncement(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminAnnouncements); !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	cur, err := s.svc.DB.GetAnnouncementByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, service.ErrNotFound)
			return
		}
		writeErr(w, err)
		return
	}
	var req struct {
		Kind      *string       `json:"kind"`
		Audience  *string       `json:"audience"`
		Title     *string       `json:"title"`
		Body      *string       `json:"body"`
		Pinned    *bool         `json:"pinned"`
		Status    *int          `json:"status"`
		ExpiresAt optionalInt64 `json:"expiresAt"`
		TargetIDs *[]int64      `json:"targetUserIds"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Kind != nil {
		cur.Kind = *req.Kind
	}
	if req.Audience != nil {
		cur.Audience = *req.Audience
	}
	if req.Title != nil {
		cur.Title = *req.Title
	}
	if req.Body != nil {
		cur.Body = *req.Body
	}
	if req.Pinned != nil {
		cur.Pinned = *req.Pinned
	}
	if req.Status != nil {
		if *req.Status != 0 && *req.Status != 1 {
			writeErr(w, fmt.Errorf("%w: 非法公告状态", service.ErrBadRequest))
			return
		}
		cur.Status = *req.Status
	}
	if req.ExpiresAt.Set {
		if req.ExpiresAt.Val != nil && *req.ExpiresAt.Val <= 0 {
			writeErr(w, fmt.Errorf("%w: expiresAt 必须大于 0（永不过期请留空）", service.ErrBadRequest))
			return
		}
		cur.ExpiresAt = req.ExpiresAt.Val
	}
	if err := validateAnnouncementFields(cur.Kind, cur.Audience, cur.Body, cur.Status); err != nil {
		writeErr(w, err)
		return
	}
	if req.TargetIDs != nil {
		targetIDs, err := s.validateAnnouncementTargetUserIDs(r.Context(), *req.TargetIDs)
		if err != nil {
			writeErr(w, err)
			return
		}
		cur.TargetIDs = targetIDs
	} else if cur.Audience == "all" {
		cur.TargetIDs = []int64{}
	} else {
		cur.TargetIDs = nil
	}
	updated, err := s.svc.DB.UpdateAnnouncement(r.Context(), cur)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, service.ErrNotFound)
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) validateAnnouncementTargetUserIDs(ctx context.Context, rawIDs []int64) ([]int64, error) {
	if rawIDs == nil {
		return nil, nil
	}
	seen := make(map[int64]struct{}, len(rawIDs))
	out := make([]int64, 0, len(rawIDs))
	for _, uid := range rawIDs {
		if uid <= 0 {
			return nil, fmt.Errorf("%w: targetUserIds 包含非法用户 ID", service.ErrBadRequest)
		}
		if _, dup := seen[uid]; dup {
			continue
		}
		seen[uid] = struct{}{}
		out = append(out, uid)
	}
	existing, err := s.svc.DB.ExistingUserIDs(ctx, out)
	if err != nil {
		return nil, err
	}
	for _, uid := range out {
		if !existing[uid] {
			return nil, fmt.Errorf("%w: 目标用户 ID %d 不存在", service.ErrBadRequest, uid)
		}
	}
	return out, nil
}

func (s *Server) handleAdminDeleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminAnnouncements); !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	if err := s.svc.DB.DeleteAnnouncement(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, service.ErrNotFound)
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleAdminListMailDomains(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminMail); !ok {
		return
	}
	items, err := s.svc.DB.ListMailDomains(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(items))
}

func (s *Server) handleAdminCreateMailDomain(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminMail); !ok {
		return
	}
	var req struct {
		Domain string `json:"domain"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	domain := strings.ToLower(strings.TrimSpace(req.Domain))
	if !isValidMailDomain(domain) {
		writeErr(w, fmt.Errorf("%w: 非法域名格式", service.ErrBadRequest))
		return
	}
	if err := s.svc.DB.CreateMailDomain(r.Context(), domain); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, service.ErrConflict)
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"domain": domain})
}

func (s *Server) handleAdminDeleteMailDomain(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminMail); !ok {
		return
	}
	if err := s.svc.DB.DeleteMailDomain(r.Context(), r.PathValue("domain")); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, service.ErrNotFound)
		case errors.Is(err, store.ErrConflict):
			writeErr(w, service.ErrConflict)
		default:
			writeErr(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleAdminListGroupMailDomains(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminMail); !ok {
		return
	}
	items, err := s.svc.DB.ListGroupMailDomains(r.Context(), r.URL.Query().Get("groupName"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(items))
}

func (s *Server) handleAdminSetGroupMailDomain(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminMail); !ok {
		return
	}
	var req struct {
		GroupName      string `json:"groupName"`
		Domain         string `json:"domain"`
		ReceiveEnabled bool   `json:"receiveEnabled"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.GroupName = strings.TrimSpace(req.GroupName)
	req.Domain = strings.ToLower(strings.TrimSpace(req.Domain))
	if req.GroupName == "" || req.Domain == "" {
		writeErr(w, fmt.Errorf("%w: groupName 和 domain 不能为空", service.ErrBadRequest))
		return
	}
	if _, err := s.svc.DB.GetUserGroup(r.Context(), req.GroupName); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, service.ErrNotFound)
			return
		}
		writeErr(w, err)
		return
	}
	exists, err := s.svc.DB.HasMailDomain(r.Context(), req.Domain)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !exists {
		writeErr(w, service.ErrNotFound)
		return
	}
	if err := s.svc.DB.SetGroupMailDomain(r.Context(), req.GroupName, req.Domain, req.ReceiveEnabled); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (s *Server) handleAdminListMailAddresses(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminMail); !ok {
		return
	}
	var uid int64
	if rawUID := strings.TrimSpace(r.URL.Query().Get("userId")); rawUID != "" {
		parsed, err := strconv.ParseInt(rawUID, 10, 64)
		if err != nil || parsed <= 0 {
			writeErr(w, service.ErrBadRequest)
			return
		}
		uid = parsed
	}
	items, err := s.svc.DB.ListMailAddressesByUser(r.Context(), uid)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(items))
}

func (s *Server) handleAdminUpdateMailAddress(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminMail); !ok {
		return
	}
	var req struct {
		Address string `json:"address"`
		Action  string `json:"action"` // freeze, active, delete
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	switch req.Action {
	case "freeze":
		if err := s.svc.DB.UpdateMailAddressStatus(r.Context(), req.Address, "frozen"); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeErr(w, service.ErrNotFound)
				return
			}
			writeErr(w, err)
			return
		}
	case "active":
		if err := s.svc.DB.UpdateMailAddressStatus(r.Context(), req.Address, "active"); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeErr(w, service.ErrNotFound)
				return
			}
			writeErr(w, err)
			return
		}
	case "delete":
		if err := s.svc.DB.DeleteMailAddress(r.Context(), req.Address); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeErr(w, service.ErrNotFound)
				return
			}
			writeErr(w, err)
			return
		}
	default:
		writeErr(w, service.ErrBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAdminListUnbinds(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminUnbind); !ok {
		return
	}
	items, err := s.svc.DB.ListUnbindRequests(r.Context(), 0, r.URL.Query().Get("status"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(items))
}

func (s *Server) handleAdminReviewUnbind(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminUnbind)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	var req struct {
		Approve bool   `json:"approve"`
		Note    string `json:"note"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.DB.ReviewUnbindRequest(r.Context(), id, req.Approve, p.User.ID, req.Note); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, service.ErrNotFound)
		case errors.Is(err, store.ErrConflict):
			writeErr(w, service.ErrConflict)
		default:
			writeErr(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"reviewed": true})
}

func (s *Server) handleAdminListMailInboundLogs(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminMail)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := clampLimit(q.Get("limit"), 50, 200)
	offset := clampOffset(q.Get("offset"))
	items, total, err := s.svc.AdminListMailInboundLogs(r.Context(), p, q.Get("outcome"), q.Get("q"), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items), "total": total})
}

func (s *Server) handleAdminListMailTrash(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminMail)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := clampLimit(q.Get("limit"), 50, 200)
	offset := clampOffset(q.Get("offset"))
	items, total, totalBytes, err := s.svc.AdminListSystemTrashMails(r.Context(), p, q.Get("q"), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":      nonNilSlice(items),
		"total":      total,
		"totalBytes": totalBytes,
	})
}

func (s *Server) handleAdminPurgeMailTrash(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminMail)
	if !ok {
		return
	}
	if err := s.svc.AdminPurgeSystemTrashMail(r.Context(), p, r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"purged": true})
}

func (s *Server) handleAdminPurgeAllMailTrash(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminMail)
	if !ok {
		return
	}
	res, err := s.svc.AdminPurgeAllSystemTrashMails(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAdminTrafficDaily(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAnyAdminPerm(w, r, perm.AdminAudit, perm.AdminSystem); !ok {
		return
	}
	days := clampLimit(r.URL.Query().Get("days"), 14, 365)
	items, err := s.svc.DB.ListTrafficDaily(r.Context(), days)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(items))
}

func (s *Server) handleAdminTrafficLogs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAnyAdminPerm(w, r, perm.AdminAudit, perm.AdminSystem); !ok {
		return
	}
	q := r.URL.Query()
	limit := clampLimit(q.Get("limit"), 50, 200)
	offset := clampOffset(q.Get("offset"))
	items, total, err := s.svc.DB.ListTrafficLogs(r.Context(), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items), "total": total})
}

func (s *Server) handleAdminAuditLogs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminAudit); !ok {
		return
	}
	q := r.URL.Query()
	limit := clampLimit(q.Get("limit"), 50, 200)
	offset := clampOffset(q.Get("offset"))
	items, total, err := s.svc.DB.ListAuditLogs(r.Context(), q.Get("action"), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items), "total": total})
}

func (s *Server) handleAdminGetSettings(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminSystem); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.svc.Settings.Export(r.Context()))
}

func (s *Server) handleAdminSetSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminSystem)
	if !ok {
		return
	}
	var req map[settings.Key]string
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	for k := range req {
		if settings.IsSecretKey(k) {
			writeErr(w, fmt.Errorf("%w: 密钥类配置禁止通过此接口修改", service.ErrForbidden))
			return
		}
		switch k {
		case settings.KeyUploadCacheEnabled, settings.KeyUploadCacheDir, settings.KeyUploadCacheMaxBytes:
			writeErr(w, fmt.Errorf("%w: 本地上传缓存配置请通过上传缓存专用接口修改", service.ErrBadRequest))
			return
		}
	}
	if err := s.svc.Settings.SetMany(r.Context(), req, p.User.ID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.svc.Settings.Export(r.Context()))
}

func (s *Server) handleAdminResetSetting(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminSystem); !ok {
		return
	}
	var req struct {
		Key settings.Key `json:"key"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if settings.IsSecretKey(req.Key) {
		writeErr(w, fmt.Errorf("%w: 密钥类配置禁止重置", service.ErrForbidden))
		return
	}
	if err := s.svc.Settings.Reset(r.Context(), req.Key); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"reset": true})
}

func (s *Server) handleAdminDBStats(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminSystem); !ok {
		return
	}
	st, err := s.svc.DB.Stats(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleAdminDBCheckpoint(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminSystem); !ok {
		return
	}
	if err := s.svc.DB.CheckpointWAL(r.Context(), true); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"checkpointed": true})
}

func (s *Server) handleAdminDBIntegrity(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminSystem); !ok {
		return
	}
	lines, err := s.svc.DB.IntegrityCheck(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": lines})
}

func (s *Server) handleAdminDBOptimize(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminSystem); !ok {
		return
	}
	var req struct {
		Vacuum bool `json:"vacuum"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.DB.Optimize(r.Context(), req.Vacuum); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"optimized": true})
}

func (s *Server) handleAdminGetCryptoKeys(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminSystem)
	if !ok {
		return
	}
	view, err := s.svc.AdminGetCryptoKeyring(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func parseCryptoKeyID(raw string) (int64, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%w: 无效的密钥 ID", service.ErrBadRequest)
	}
	return id, nil
}

func (s *Server) handleAdminAddCryptoKey(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminSystem)
	if !ok {
		return
	}
	var req service.AdminConfigureCryptoKeyInput
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.AdminAddCryptoKey(r.Context(), p, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAdminReplaceCryptoKey(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminSystem)
	if !ok {
		return
	}
	keyID, err := parseCryptoKeyID(r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	var req service.AdminConfigureCryptoKeyInput
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.AdminReplaceCryptoKey(r.Context(), p, keyID, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAdminDeleteCryptoKey(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminSystem)
	if !ok {
		return
	}
	keyID, err := parseCryptoKeyID(r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	view, err := s.svc.AdminDeleteCryptoKey(r.Context(), p, keyID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
