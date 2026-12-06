package httpapi

import (
	"net/http"
	"strconv"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
)

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.svc.SetupStatus(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleSetupAdmin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Account     string `json:"account"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
		SiteName    string `json:"siteName"`
		SystemMode  string `json:"systemMode"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.SetupAdmin(r.Context(), req.Account, req.Password, req.DisplayName, req.SiteName, req.SystemMode, s.realIP(r), r.UserAgent())
	if err != nil {
		writeErr(w, err)
		return
	}
	setSessionCookie(w, r, res.Token, res.ExpiresAt)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Account     string `json:"account"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
		InviteCode  string `json:"inviteCode"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.Register(r.Context(), req.Account, req.Password, req.DisplayName, req.InviteCode, s.realIP(r), r.UserAgent())
	if err != nil {
		writeErr(w, err)
		return
	}
	setSessionCookie(w, r, res.Token, res.ExpiresAt)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Account  string `json:"account"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.Login(r.Context(), req.Account, req.Password, s.realIP(r), r.UserAgent())
	if err != nil {
		writeErr(w, err)
		return
	}
	setSessionCookie(w, r, res.Token, res.ExpiresAt)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	_ = s.svc.Logout(r.Context(), extractToken(r))
	clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"loggedOut": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if p.IsGuest {
		writeJSON(w, http.StatusOK, map[string]any{
			"guest":       true,
			"groupName":   p.Group.Name,
			"permissions": p.Group.Permissions,
			"quotas":      p.Quotas,
		})
		return
	}
	view, err := s.svc.BuildUserView(r.Context(), p.User)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"guest": false,
		"user":  view,
	})
}

func (s *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		DisplayName string `json:"displayName"`
	}
	if err := decodeJSON(r, &req); err != nil {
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
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.ChangePassword(r.Context(), p, req.OldPassword, req.NewPassword); err != nil {
		writeErr(w, err)
		return
	}
	clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"changed": true})
}

func (s *Server) handleListAnnouncements(w http.ResponseWriter, r *http.Request) {
	p, _ := s.authn(r)
	uid := int64(0)
	if !p.IsGuest {
		uid = p.User.ID
	}
	items, err := s.svc.DB.ListAnnouncementsForUser(r.Context(), uid, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleMarkAnnouncementRead(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	if err := s.svc.DB.MarkAnnouncementRead(r.Context(), id, p.User.ID); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"read": true})
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.svc.DB.ListAPIKeysByUser(r.Context(), p.User.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Name      string   `json:"name"`
		Scopes    []string `json:"scopes"`
		Workspace string   `json:"workspace"`
		TTLSec    int64    `json:"ttlSec"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	item, rawKey, err := s.svc.CreateAPIKey(r.Context(), p, req.Name, req.Scopes, req.Workspace, req.TTLSec)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"key":    rawKey,
		"record": item,
	})
}

func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.DB.DeleteAPIKey(r.Context(), p.User.ID, r.PathValue("id")); err != nil {
		writeErr(w, service.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleSDKVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version": "2.0.0",
		"apiBase": "/api",
		"modes":   []string{"direct", "proxy", "proxy_decrypt"},
		"crypto":  "XPHCRPT1",
	})
}
