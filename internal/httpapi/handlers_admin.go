package httpapi

import (
	"net/http"
	"strconv"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

// Multi-Storage Admin Endpoints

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
	if err := decodeJSON(r, &req); err != nil {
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
	if err := decodeJSON(r, &cfg); err != nil {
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
	if r.ContentLength > 0 {
		var cfg storage.BackendConfig
		if err := decodeJSON(r, &cfg); err != nil {
			writeErr(w, err)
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
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminUsers); !ok {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	users, total, err := s.svc.DB.ListUsers(r.Context(), q.Get("q"), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	views := make([]service.PublicUserView, 0, len(users))
	for _, u := range users {
		if v, err := s.svc.BuildUserView(r.Context(), u); err == nil {
			views = append(views, v)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": views, "total": total})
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
	if err := decodeJSON(r, &req); err != nil {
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
	if err := decodeJSON(r, &req); err != nil {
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
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleAdminUpsertGroup(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminGroups)
	if !ok {
		return
	}
	var req service.GroupWithQuotas
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.Name = r.PathValue("name")
	if err := s.svc.AdminUpsertGroup(r.Context(), p, req); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (s *Server) handleAdminDeleteGroup(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminGroups); !ok {
		return
	}
	if err := s.svc.DB.DeleteUserGroup(r.Context(), r.PathValue("name")); err != nil {
		writeErr(w, service.ErrConflict)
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
		if n, err := strconv.Atoi(v); err == nil {
			status = n
		}
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	files, total, err := s.svc.DB.ListFiles(r.Context(), q.Get("storageId"), status, q.Get("q"), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": files, "total": total})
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
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.DB.UpdateFileStatus(r.Context(), r.PathValue("checksum"), req.Status, req.Reason, p.User.ID); err != nil {
		writeErr(w, service.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true})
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
	uid, _ := strconv.ParseInt(r.URL.Query().Get("userId"), 10, 64)
	items, err := s.svc.DB.ListArchiveBatches(r.Context(), uid, 0)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleAdminRestoreArchive(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminFiles)
	if !ok {
		return
	}
	if err := s.svc.RestoreArchiveBatch(r.Context(), p, r.PathValue("id"), true); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"restored": true})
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
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleAdminCreateInvite(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminInvites)
	if !ok {
		return
	}
	var req struct {
		Code         string `json:"code"`
		GroupName    string `json:"groupName"`
		MaxUses      int    `json:"maxUses"`
		Note         string `json:"note"`
		ExpiresInSec int64  `json:"expiresInSec"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	code := req.Code
	if code == "" {
		raw, _, _ := auth.GenerateOpaqueToken(6)
		code = "XPH-" + raw
	}
	exp := int64(0)
	if req.ExpiresInSec > 0 {
		exp = time.Now().Unix() + req.ExpiresInSec
	}
	inv, err := s.svc.DB.CreateInviteCode(r.Context(), store.InviteCode{
		Code: code, GroupName: req.GroupName, MaxUses: req.MaxUses,
		Status: 1, Note: req.Note, CreatedBy: p.User.ID, ExpiresAt: exp,
	})
	if err != nil {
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
	if err != nil {
		writeErr(w, service.ErrBadRequest)
		return
	}
	var req struct {
		Status int `json:"status"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.DB.UpdateInviteStatus(r.Context(), id, req.Status); err != nil {
		writeErr(w, service.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true})
}

func (s *Server) handleAdminDeleteInvite(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminInvites); !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, service.ErrBadRequest)
		return
	}
	if err := s.svc.DB.DeleteInviteCode(r.Context(), id); err != nil {
		writeErr(w, service.ErrNotFound)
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
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleAdminCreateAnnouncement(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminAnnouncements)
	if !ok {
		return
	}
	var req store.Announcement
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.CreatedBy = p.User.ID
	if req.Status == 0 {
		req.Status = 1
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
	if err != nil {
		writeErr(w, service.ErrBadRequest)
		return
	}
	var req store.Announcement
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.ID = id
	if err := s.svc.DB.UpdateAnnouncement(r.Context(), req); err != nil {
		writeErr(w, service.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (s *Server) handleAdminDeleteAnnouncement(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminAnnouncements); !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, service.ErrBadRequest)
		return
	}
	if err := s.svc.DB.DeleteAnnouncement(r.Context(), id); err != nil {
		writeErr(w, service.ErrNotFound)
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
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleAdminCreateMailDomain(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminMail); !ok {
		return
	}
	var req struct {
		Domain string `json:"domain"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.DB.CreateMailDomain(r.Context(), req.Domain); err != nil {
		writeErr(w, service.ErrConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"domain": req.Domain})
}

func (s *Server) handleAdminDeleteMailDomain(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminMail); !ok {
		return
	}
	if err := s.svc.DB.DeleteMailDomain(r.Context(), r.PathValue("domain")); err != nil {
		writeErr(w, service.ErrConflict)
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
	writeJSON(w, http.StatusOK, items)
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
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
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
	uid, _ := strconv.ParseInt(r.URL.Query().Get("userId"), 10, 64)
	items, err := s.svc.DB.ListMailAddressesByUser(r.Context(), uid)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleAdminUpdateMailAddress(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminMail); !ok {
		return
	}
	var req struct {
		Address string `json:"address"`
		Action  string `json:"action"` // freeze, active, delete
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	switch req.Action {
	case "freeze", "frozen":
		if err := s.svc.DB.UpdateMailAddressStatus(r.Context(), req.Address, "frozen"); err != nil {
			writeErr(w, service.ErrNotFound)
			return
		}
	case "active":
		if err := s.svc.DB.UpdateMailAddressStatus(r.Context(), req.Address, "active"); err != nil {
			writeErr(w, service.ErrNotFound)
			return
		}
	case "delete":
		if err := s.svc.DB.DeleteMailAddress(r.Context(), req.Address); err != nil {
			writeErr(w, service.ErrNotFound)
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
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleAdminReviewUnbind(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireAdminPerm(w, r, perm.AdminUnbind)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, service.ErrBadRequest)
		return
	}
	var req struct {
		Approve bool   `json:"approve"`
		Note    string `json:"note"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.DB.ReviewUnbindRequest(r.Context(), id, req.Approve, p.User.ID, req.Note); err != nil {
		writeErr(w, service.ErrConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"reviewed": true})
}

func (s *Server) handleAdminTrafficDaily(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminSystem); !ok {
		return
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	items, err := s.svc.DB.ListTrafficDaily(r.Context(), days)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleAdminTrafficLogs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminSystem); !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	items, total, err := s.svc.DB.ListTrafficLogs(r.Context(), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
}

func (s *Server) handleAdminAuditLogs(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireAdminPerm(w, r, perm.AdminAudit); !ok {
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	items, total, err := s.svc.DB.ListAuditLogs(r.Context(), q.Get("action"), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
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
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.Settings.SetMany(r.Context(), req, p.User.ID); err != nil {
		writeErr(w, service.ErrBadRequest)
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
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.Settings.Reset(r.Context(), req.Key); err != nil {
		writeErr(w, service.ErrBadRequest)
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
	_ = decodeJSON(r, &req)
	if err := s.svc.DB.Optimize(r.Context(), req.Vacuum); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"optimized": true})
}
