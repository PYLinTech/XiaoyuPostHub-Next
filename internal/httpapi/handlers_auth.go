package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/sdkasset"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/storage"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.svc.SetupStatus(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleSetupValidate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Step          string `json:"step"`
		Token         string `json:"token"`
		Account       string `json:"account"`
		Password      string `json:"password"`
		EncryptionKey string `json:"encryptionKey"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.ValidateSetupStep(r.Context(), req.Step, req.Token, req.Account, req.Password, req.EncryptionKey); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"valid": true})
}

func (s *Server) handleSetupAdmin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token         string `json:"token"`
		Account       string `json:"account"`
		Password      string `json:"password"`
		DisplayName   string `json:"displayName"`
		SiteName      string `json:"siteName"`
		SystemMode    string `json:"systemMode"`
		EncryptionKey string `json:"encryptionKey"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.SetupAdmin(r.Context(), req.Token, req.Account, req.Password, req.DisplayName, req.SiteName, req.SystemMode, req.EncryptionKey, s.realIP(r), r.UserAgent())
	if err != nil {
		writeErr(w, err)
		return
	}
	s.setSessionCookie(w, r, res.Token, res.ExpiresAt)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Account     string `json:"account"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
		InviteCode  string `json:"inviteCode"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.Register(r.Context(), req.Account, req.Password, req.DisplayName, req.InviteCode, s.realIP(r), r.UserAgent())
	if err != nil {
		writeErr(w, err)
		return
	}
	s.setSessionCookie(w, r, res.Token, res.ExpiresAt)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Account  string `json:"account"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.Login(r.Context(), req.Account, req.Password, s.realIP(r), r.UserAgent())
	if err != nil {
		writeErr(w, err)
		return
	}
	s.setSessionCookie(w, r, res.Token, res.ExpiresAt)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	_ = s.svc.Logout(r.Context(), extractToken(r))
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"loggedOut": true})
}

func (s *Server) handleProfile(w http.ResponseWriter, r *http.Request) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	chunkSize := storage.DefaultUploadChunkBytes
	if pools := s.svc.Storage.List(); len(pools) > 0 && pools[0].UploadChunkBytes > 0 {
		chunkSize = pools[0].UploadChunkBytes
	}
	uploadCfg := map[string]any{
		"chunkSize":      chunkSize,
		"maxConcurrency": 4,
		"maxTasks":       8,
	}
	if p.IsGuest {
		var storageLimit int64
		if lim := p.Quotas["storage"]; lim != nil {
			storageLimit = *lim
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"group":        p.Group,
			"permissions":  p.Group.Permissions,
			"quotas":       p.Quotas,
			"storageUsed":  int64(0),
			"storageLimit": storageLimit,
			"isGuest":      true,
			"actorKey":     string(p.ActorType()) + ":" + p.ActorID(),
			"upload":       uploadCfg,
		})
		return
	}
	view := s.svc.BuildUserViewWithGroup(r.Context(), p.User, p.Group, p.Quotas)
	var storageLimit int64
	if !p.HasPerm(perm.BypassQuota) {
		if lim := view.Quotas["storage"]; lim != nil {
			storageLimit = *lim
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user":         view,
		"group":        p.Group,
		"permissions":  p.Group.Permissions,
		"quotas":       view.Quotas,
		"storageUsed":  view.StorageUsed,
		"storageLimit": storageLimit,
		"isGuest":      false,
		"actorKey":     string(p.ActorType()) + ":" + p.ActorID(),
		"upload":       uploadCfg,
	})
}

func (s *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	var req struct {
		DisplayName string `json:"displayName"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	view, err := s.svc.UpdateProfile(r.Context(), p, req.DisplayName)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	var req struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.ChangePassword(r.Context(), p, req.OldPassword, req.NewPassword); err != nil {
		writeErr(w, err)
		return
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"changed": true})
}

func (s *Server) handleListAnnouncements(w http.ResponseWriter, r *http.Request) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	uid := int64(0)
	if !p.IsGuest {
		uid = p.User.ID
	}
	items, err := s.svc.DB.ListAnnouncementsForUser(r.Context(), uid, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	kindsFilter := make(map[string]bool)
	for _, raw := range strings.Split(r.URL.Query().Get("kinds"), ",") {
		if k := strings.TrimSpace(raw); k != "" {
			kindsFilter[k] = true
		}
	}
	var ticker *store.Announcement
	filtered := make([]store.Announcement, 0, len(items))
	for _, it := range items {
		if it.Kind == "ticker" && ticker == nil {
			cp := it
			ticker = &cp
		}
		if len(kindsFilter) == 0 || kindsFilter[it.Kind] {
			filtered = append(filtered, it)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ticker": ticker,
		"items":  filtered,
	})
}

func (s *Server) handleMarkAnnouncementRead(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	ann, err := s.svc.DB.GetAnnouncementByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, service.ErrNotFound)
			return
		}
		writeErr(w, err)
		return
	}
	if !isAnnouncementVisibleToUser(ann, p.User.ID, time.Now().Unix()) {
		writeErr(w, service.ErrNotFound)
		return
	}
	if err := s.svc.DB.MarkAnnouncementRead(r.Context(), id, p.User.ID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"read": true})
}

func isAnnouncementVisibleToUser(ann store.Announcement, userID, now int64) bool {
	if ann.Status != 1 || (ann.ExpiresAt != nil && *ann.ExpiresAt <= now) {
		return false
	}
	if ann.Audience == "all" || len(ann.TargetIDs) == 0 {
		return true
	}
	for _, tid := range ann.TargetIDs {
		if tid == userID {
			return true
		}
	}
	return false
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	rt := s.svc.Settings.Runtime(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"encryptionReady": s.svc.HasEncryptionReady(),
		"storageReady":    s.svc.HasActiveStorage(),
		"siteName":        rt.Site.Name,
	})
}

func (s *Server) handleAPIKeySDK(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	if !s.svc.Settings.Runtime(r.Context()).Site.APIEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	if !p.HasPerm(perm.API) {
		writeErr(w, service.ErrForbidden)
		return
	}
	data, err := sdkasset.Zip()
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+sdkasset.ZipFileName()+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	if !s.svc.Settings.Runtime(r.Context()).Site.APIEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	p, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	items, err := s.svc.DB.ListAPIKeysByUser(r.Context(), p.User.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items)})
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	if !s.svc.Settings.Runtime(r.Context()).Site.APIEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	p, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Name          string   `json:"name"`
		Scopes        []string `json:"scopes"`
		Workspace     string   `json:"workspace"`
		WorkspacePath string   `json:"workspacePath"`
		TTLSec        *int64   `json:"ttlSec"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	ws := strings.TrimSpace(req.Workspace)
	if ws == "" {
		ws = strings.TrimSpace(req.WorkspacePath)
	}
	item, rawKey, err := s.svc.CreateAPIKey(r.Context(), p, req.Name, req.Scopes, ws, req.TTLSec)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"key":    rawKey,
		"record": item,
	})
}

func (s *Server) handleUpdateAPIKey(w http.ResponseWriter, r *http.Request) {
	if !s.svc.Settings.Runtime(r.Context()).Site.APIEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	p, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Name   *string   `json:"name"`
		Scopes *[]string `json:"scopes"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Name == nil && req.Scopes == nil {
		writeErr(w, fmt.Errorf("%w: 请至少提供名称或权限之一", service.ErrBadRequest))
		return
	}
	item, err := s.svc.UpdateAPIKey(r.Context(), p, r.PathValue("id"), req.Name, req.Scopes)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	if !s.svc.Settings.Runtime(r.Context()).Site.APIEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	p, ok := s.requireSessionUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.DB.DeleteAPIKey(r.Context(), p.User.ID, r.PathValue("id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, service.ErrNotFound)
			return
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleSDKVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version": sdkasset.Version,
		"apiBase": "/api",
		"modes":   []string{"direct", "proxy", "proxy_decrypt"},
		"crypto":  "XPHCRPT1",
	})
}
