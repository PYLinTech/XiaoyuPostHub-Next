package httpapi

import (
	"net/http"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func (s *Server) handleListShares(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.svc.DB.ListSharesByUser(r.Context(), p.User.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req service.CreateShareRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	sh, err := s.svc.CreateShare(r.Context(), p, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sh)
}

func (s *Server) handleUpdateShare(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	sh, err := s.svc.DB.GetShare(r.Context(), r.PathValue("id"))
	if err != nil || sh.UserID != p.User.ID {
		writeErr(w, service.ErrNotFound)
		return
	}
	var req struct {
		AccessMode   *string `json:"accessMode"`
		Password     *string `json:"password"`
		MarkdownBody *string `json:"markdownBody"`
		MaxViews     *int64  `json:"maxViews"`
		MaxDownloads *int64  `json:"maxDownloads"`
		Status       *int    `json:"status"`
		ExpiresInSec *int64  `json:"expiresInSec"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.AccessMode != nil {
		sh.AccessMode = *req.AccessMode
	}
	if req.Password != nil && *req.Password != "" {
		hash, err := auth.HashSharePassword(*req.Password)
		if err != nil {
			writeErr(w, service.ErrBadRequest)
			return
		}
		sh.PasswordHash = hash
	}
	if req.MarkdownBody != nil {
		sh.MarkdownBody = *req.MarkdownBody
	}
	if req.MaxViews != nil {
		sh.MaxViews = *req.MaxViews
	}
	if req.MaxDownloads != nil {
		sh.MaxDownloads = *req.MaxDownloads
	}
	if req.Status != nil {
		sh.Status = *req.Status
	}
	if req.ExpiresInSec != nil {
		if *req.ExpiresInSec > 0 {
			sh.ExpiresAt = time.Now().Unix() + *req.ExpiresInSec
		} else {
			sh.ExpiresAt = 0
		}
	}
	if err := s.svc.DB.UpdateShare(r.Context(), sh); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sh)
}

func (s *Server) handleDeleteShare(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.DB.DeleteShare(r.Context(), p.User.ID, r.PathValue("id")); err != nil {
		writeErr(w, service.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleShareAccesses(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	sh, err := s.svc.DB.GetShare(r.Context(), r.PathValue("id"))
	if err != nil || (sh.UserID != p.User.ID && !p.HasPerm(perm.AdminFiles)) {
		writeErr(w, service.ErrNotFound)
		return
	}
	items, err := s.svc.DB.ListShareAccesses(r.Context(), sh.ID, 100)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreatePickup(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		MaxUses int64 `json:"maxUses"`
		TTLSec  int64 `json:"ttlSec"`
	}
	_ = decodeJSON(r, &req)
	pc, err := s.svc.CreatePickupCode(r.Context(), p, r.PathValue("id"), req.MaxUses, req.TTLSec)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pc)
}

func (s *Server) handleListPickups(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	sh, err := s.svc.DB.GetShare(r.Context(), r.PathValue("id"))
	if err != nil || sh.UserID != p.User.ID {
		writeErr(w, service.ErrNotFound)
		return
	}
	items, err := s.svc.DB.ListPickupCodesByShare(r.Context(), sh.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleDeletePickup(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.DB.DeletePickupCode(r.Context(), p.User.ID, r.PathValue("code")); err != nil {
		writeErr(w, service.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleOpenShare(w http.ResponseWriter, r *http.Request) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	_ = decodeJSON(r, &req)
	meta, nodes, openErr := s.svc.OpenShare(r.Context(), p, r.PathValue("id"), req.Password)
	if openErr != nil {
		if meta.RequiresAuth {
			writeJSON(w, http.StatusOK, map[string]any{"meta": meta, "nodes": []any{}})
			return
		}
		writeErr(w, openErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"meta": meta, "nodes": nodes})
}

func (s *Server) handleShareDelivery(w http.ResponseWriter, r *http.Request) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Password   string                `json:"password"`
		TargetPath string                `json:"targetPath"`
		Purpose    store.Purpose         `json:"purpose"`
		PreferMode store.DeliveryMode    `json:"preferMode"`
		ClientJWK  *service.ClientRSAJWK `json:"clientJwk"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Purpose == "" {
		req.Purpose = store.PurposeDownload
	}
	plan, err := s.svc.PrepareShareDelivery(r.Context(), p, r.PathValue("id"), req.Password, req.TargetPath, req.Purpose, req.PreferMode, req.ClientJWK)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleResolvePickup(w http.ResponseWriter, r *http.Request) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	meta, nodes, err := s.svc.ResolvePickupCode(r.Context(), p, r.PathValue("code"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"meta": meta, "nodes": nodes})
}

func (s *Server) handleListDirectLinks(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.svc.DB.ListDirectLinksByUser(r.Context(), p.User.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateDirectLink(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path         string `json:"path"`
		MaxDownloads int64  `json:"maxDownloads"`
		ExpiresInSec int64  `json:"expiresInSec"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	dl, err := s.svc.CreateDirectLink(r.Context(), p, req.Path, req.MaxDownloads, req.ExpiresInSec)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dl)
}

func (s *Server) handleUpdateDirectLink(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Enabled      bool  `json:"enabled"`
		MaxDownloads int64 `json:"maxDownloads"`
		ExpiresInSec int64 `json:"expiresInSec"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	exp := int64(0)
	if req.ExpiresInSec > 0 {
		exp = time.Now().Unix() + req.ExpiresInSec
	}
	if err := s.svc.DB.UpdateDirectLink(r.Context(), p.User.ID, r.PathValue("id"), req.Enabled, req.MaxDownloads, exp); err != nil {
		writeErr(w, service.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true})
}

func (s *Server) handleDeleteDirectLink(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.DB.DeleteDirectLink(r.Context(), p.User.ID, r.PathValue("id")); err != nil {
		writeErr(w, service.ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleDirectLinkServe(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.ServeDirectLink(r.Context(), r.PathValue("token"), s.realIP(r), w, r); err != nil {
		writeErr(w, err)
	}
}
