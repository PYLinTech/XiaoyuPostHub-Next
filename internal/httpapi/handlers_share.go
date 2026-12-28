package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func toShare(p service.Principal, sh store.Share) map[string]any {
	var exp, maxViews, maxDel int64
	if sh.ExpiresAt != nil {
		exp = *sh.ExpiresAt
	}
	if sh.MaxViews != nil {
		maxViews = *sh.MaxViews
	}
	if sh.MaxDownloads != nil {
		maxDel = *sh.MaxDownloads
	}
	return map[string]any{
		"id":             sh.ID,
		"ownerId":        sh.UserID,
		"rootPath":       p.RelativeWorkspacePath(sh.RootPath),
		"kind":           sh.Kind,
		"name":           sh.Name,
		"accessMode":     sh.AccessMode,
		"hasPassword":    sh.AccessMode == "password" || sh.PasswordHash != "",
		"allowDownload":  true,
		"allowPreview":   true,
		"allowSubpath":   true,
		"showSharerName": sh.SharerName != "",
		"sharerName":     sh.SharerName,
		"customMarkdown": sh.MarkdownBody,
		"expiresAt":      exp,
		"maxViews":       maxViews,
		"views":          sh.Views,
		"maxDeliveries":  maxDel,
		"deliveries":     sh.Downloads,
		"maxVisits":      maxDel,
		"visits":         sh.Downloads,
		"disabled":       sh.Status == 0,
		"createdAt":      sh.CreatedAt,
		"updatedAt":      sh.UpdatedAt,
	}
}

func toPickup(pc store.PickupCode) map[string]any {
	var maxUses, exp int64
	if pc.MaxUses != nil {
		maxUses = *pc.MaxUses
	}
	if pc.ExpiresAt != nil {
		exp = *pc.ExpiresAt
	}
	return map[string]any{
		"code":      pc.Code,
		"shareId":   pc.ShareID,
		"maxUses":   maxUses,
		"usedCount": pc.Uses,
		"expiresAt": exp,
		"disabled":  false,
		"createdBy": pc.UserID,
		"createdAt": pc.CreatedAt,
	}
}

func toDirectLink(p service.Principal, dl store.DirectLink) map[string]any {
	var exp int64
	if dl.ExpiresAt != nil {
		exp = *dl.ExpiresAt
	}
	var maxHits int64
	if dl.MaxDownloads != nil {
		maxHits = *dl.MaxDownloads
	}
	var maxIPDaily int64
	if dl.MaxBytesPerIPDaily != nil {
		maxIPDaily = *dl.MaxBytesPerIPDaily
	}
	return map[string]any{
		"id":                 dl.Token,
		"ownerId":            dl.UserID,
		"checksum":           dl.FileChecksum,
		"sourcePath":         p.RelativeWorkspacePath(dl.LogicalPath),
		"sourceName":         dl.FileName,
		"mimeType":           dl.MimeType,
		"size":               dl.SizePlain,
		"expiresAt":          exp,
		"maxHits":            maxHits,
		"maxBytesPerIpDaily": maxIPDaily,
		"hits":               dl.Downloads,
		"bytesServed":        dl.BytesServed,
		"bytesServedMonth":   dl.BytesServedMonth,
		"disabled":           !dl.Enabled,
		"createdAt":          dl.CreatedAt,
		"updatedAt":          dl.UpdatedAt,
		"targetAvailable":    dl.TargetAvailable,
	}
}

func (s *Server) handleListShares(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	shares, err := s.svc.ListShares(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	limit := clampLimit(r.URL.Query().Get("limit"), 100, 500)
	offset := clampOffset(r.URL.Query().Get("offset"))
	page := paginateSlice(shares, limit, offset)
	out := make([]map[string]any, 0, len(page))
	for _, sh := range page {
		out = append(out, toShare(p, sh))
	}
	rt := s.svc.Settings.Runtime(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"items":            out,
		"markdownMaxChars": rt.Share.MarkdownMaxChars,
	})
}

func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path           string `json:"path"`
		AccessMode     string `json:"accessMode"`
		Password       string `json:"password"`
		CustomMarkdown string `json:"customMarkdown"`
		ExpiresAt      int64  `json:"expiresAt"`
		ExpiresInSec   *int64 `json:"expiresInSec"`
		MaxViews       *int64 `json:"maxViews"`
		MaxDeliveries  *int64 `json:"maxDeliveries"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if (req.MaxViews != nil && *req.MaxViews < 0) ||
		(req.MaxDeliveries != nil && *req.MaxDeliveries < 0) ||
		req.ExpiresAt < 0 {
		writeErr(w, fmt.Errorf("%w: 有效期与次数上限不得为负", service.ErrBadRequest))
		return
	}
	var maxV *int64
	if req.MaxViews != nil && *req.MaxViews > 0 {
		maxV = req.MaxViews
	}
	var maxD *int64
	if req.MaxDeliveries != nil && *req.MaxDeliveries > 0 {
		maxD = req.MaxDeliveries
	}
	expSec := req.ExpiresInSec
	if expSec == nil && req.ExpiresAt > 0 {
		diff := req.ExpiresAt - time.Now().Unix()
		if diff <= 0 {
			writeErr(w, fmt.Errorf("%w: expiresAt 必须大于当前时间", service.ErrBadRequest))
			return
		}
		expSec = &diff
	}
	sh, err := s.svc.CreateShare(r.Context(), p, service.CreateShareRequest{
		RootPath:     strings.TrimSpace(req.Path),
		AccessMode:   req.AccessMode,
		Password:     req.Password,
		MarkdownBody: req.CustomMarkdown,
		MaxViews:     maxV,
		MaxDownloads: maxD,
		ExpiresInSec: expSec,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"share": toShare(p, sh),
	})
}

func (s *Server) handleUpdateShare(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path            *string `json:"path"`
		AccessMode      *string `json:"accessMode"`
		Password        *string `json:"password"`
		CustomMarkdown  *string `json:"customMarkdown"`
		ExpiresAt       *int64  `json:"expiresAt"`
		ExpiresInSec    *int64  `json:"expiresInSec"`
		MaxViews        *int64  `json:"maxViews"`
		MaxDeliveries   *int64  `json:"maxDeliveries"`
		Disabled        *bool   `json:"disabled"`
		ExpectUpdatedAt int64   `json:"expectUpdatedAt"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	in := service.UpdateShareInput{
		RootPath:        req.Path,
		AccessMode:      req.AccessMode,
		Password:        req.Password,
		MarkdownBody:    req.CustomMarkdown,
		ExpectUpdatedAt: req.ExpectUpdatedAt,
	}
	if req.Disabled != nil {
		st := 1
		if *req.Disabled {
			st = 0
		}
		in.Status = &st
	}
	if req.MaxViews != nil {
		if *req.MaxViews < 0 {
			writeErr(w, fmt.Errorf("%w: maxViews 不得为负", service.ErrBadRequest))
			return
		}
		if *req.MaxViews == 0 {
			in.ClearMaxViews = true
		} else {
			in.MaxViews = req.MaxViews
		}
	}
	if req.MaxDeliveries != nil {
		if *req.MaxDeliveries < 0 {
			writeErr(w, fmt.Errorf("%w: 下载次数上限不得为负", service.ErrBadRequest))
			return
		}
		if *req.MaxDeliveries == 0 {
			in.ClearMaxDown = true
		} else {
			in.MaxDownloads = req.MaxDeliveries
		}
	}
	if req.ExpiresAt != nil {
		if *req.ExpiresAt < 0 {
			writeErr(w, fmt.Errorf("%w: expiresAt 不得为负", service.ErrBadRequest))
			return
		}
		if *req.ExpiresAt == 0 {
			in.ClearExpiration = true
		} else {
			diff := *req.ExpiresAt - time.Now().Unix()
			if diff <= 0 {
				writeErr(w, fmt.Errorf("%w: expiresAt 必须大于当前时间", service.ErrBadRequest))
				return
			}
			in.ExpiresInSec = &diff
		}
	} else if req.ExpiresInSec != nil {
		if *req.ExpiresInSec < 0 {
			writeErr(w, fmt.Errorf("%w: expiresInSec 不得为负", service.ErrBadRequest))
			return
		}
		if *req.ExpiresInSec == 0 {
			in.ClearExpiration = true
		} else {
			in.ExpiresInSec = req.ExpiresInSec
		}
	}
	sh, err := s.svc.UpdateShare(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"share": toShare(p, sh),
	})
}

func (s *Server) handleDeleteShare(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeleteShare(r.Context(), p, r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleShareAccesses(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	limit := clampLimit(r.URL.Query().Get("limit"), 100, 500)
	items, err := s.svc.ListShareAccesses(r.Context(), p, r.PathValue("id"), limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": nonNilSlice(items),
		"total": len(items),
	})
}

func (s *Server) handleCreatePickup(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		MaxUses *int64 `json:"maxUses"`
		TTLSec  *int64 `json:"ttlSec"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	maxUses := req.MaxUses
	if maxUses != nil && *maxUses < 0 {
		writeErr(w, fmt.Errorf("%w: maxUses 不能为负数（不限制请留空）", service.ErrBadRequest))
		return
	}
	if maxUses != nil && *maxUses == 0 {
		maxUses = nil
	}
	ttlSec := req.TTLSec
	if ttlSec != nil && *ttlSec < 0 {
		writeErr(w, fmt.Errorf("%w: ttlSec 不能为负数（永不过期请留空）", service.ErrBadRequest))
		return
	}
	if ttlSec != nil && *ttlSec == 0 {
		ttlSec = nil
	}
	pc, err := s.svc.CreatePickupCode(r.Context(), p, r.PathValue("id"), maxUses, ttlSec)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pickup": toPickup(pc),
	})
}

func (s *Server) handleListPickups(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.svc.ListPickupCodesByShare(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		out = append(out, toPickup(it))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handleDeletePickup(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeletePickupCode(r.Context(), p, r.PathValue("code")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleShareResolve(w http.ResponseWriter, r *http.Request) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	meta, nodes, openErr := s.svc.OpenShare(r.Context(), p, r.PathValue("id"), req.Password)
	if openErr != nil {
		if errors.Is(openErr, service.ErrTooManyRequests) {
			writeErr(w, openErr)
			return
		}
		if meta.RequiresAuth {
			writeJSON(w, http.StatusOK, map[string]any{
				"meta":  meta,
				"nodes": []any{},
				"share": map[string]any{
					"id":          meta.ID,
					"kind":        meta.Kind,
					"accessMode":  meta.AccessMode,
					"hasPassword": meta.AccessMode == "password",
					"rootName":    meta.Name,
					"sharerName":  meta.SharerName,
				},
				"target": map[string]any{"path": meta.Name},
			})
			return
		}
		writeErr(w, openErr)
		return
	}
	var totalSize int64
	for _, n := range nodes {
		if n.NodeType == store.NodeFile {
			totalSize += n.SizePlain
		}
	}
	var exp, maxD int64
	if meta.ExpiresAt != nil {
		exp = *meta.ExpiresAt
	}
	if meta.MaxDownloads != nil {
		maxD = *meta.MaxDownloads
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"meta":  meta,
		"nodes": nonNilSlice(nodes),
		"share": map[string]any{
			"customMarkdown": meta.MarkdownBody,
			"id":             meta.ID,
			"kind":           meta.Kind,
			"accessMode":     meta.AccessMode,
			"hasPassword":    meta.AccessMode == "password",
			"allowDownload":  true,
			"allowPreview":   true,
			"allowSubpath":   true,
			"expiresAt":      exp,
			"maxDeliveries":  maxD,
			"deliveries":     meta.Downloads,
			"maxVisits":      maxD,
			"visits":         meta.Downloads,
			"rootName":       meta.Name,
			"sharerName":     meta.SharerName,
			"size":           totalSize,
		},
		"target": map[string]any{"path": meta.Name},
	})
}

func (s *Server) handleShareList(w http.ResponseWriter, r *http.Request) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Password string `json:"password"`
		RelPath  string `json:"relPath"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	items, listErr := s.svc.ListShareNodes(r.Context(), p, r.PathValue("id"), req.RelPath, req.Password)
	if listErr != nil {
		writeErr(w, listErr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items)})
}

func (s *Server) handleShareDownload(w http.ResponseWriter, r *http.Request) {
	s.handleShareDelivery(w, r, store.PurposeDownload)
}

func (s *Server) handleSharePreview(w http.ResponseWriter, r *http.Request) {
	s.handleShareDelivery(w, r, store.PurposePreview)
}

func (s *Server) handleShareDelivery(w http.ResponseWriter, r *http.Request, purpose store.Purpose) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Password        string             `json:"password"`
		TargetPath      string             `json:"targetPath"`
		RelPath         string             `json:"relPath"`
		ClientPublicKey string             `json:"clientPublicKey"`
		PreferMode      store.DeliveryMode `json:"preferMode"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	plan, err := s.svc.PrepareShareDelivery(r.Context(), p, r.PathValue("id"), req.Password, req.TargetPath, req.RelPath, purpose, req.PreferMode, req.ClientPublicKey)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toDeliveryPlan(plan))
}

func (s *Server) handleResolvePickup(w http.ResponseWriter, r *http.Request) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	meta, nodes, pc, err := s.svc.ResolvePickupCode(r.Context(), p, r.PathValue("code"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"meta":   meta,
		"nodes":  nonNilSlice(nodes),
		"pickup": toPickup(pc),
	})
}

func (s *Server) handlePickupDownload(w http.ResponseWriter, r *http.Request) {
	s.handlePickupDelivery(w, r, store.PurposeDownload)
}

func (s *Server) handlePickupPreview(w http.ResponseWriter, r *http.Request) {
	s.handlePickupDelivery(w, r, store.PurposePreview)
}

func (s *Server) handlePickupDelivery(w http.ResponseWriter, r *http.Request, purpose store.Purpose) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		TargetPath      string             `json:"targetPath"`
		RelPath         string             `json:"relPath"`
		ClientPublicKey string             `json:"clientPublicKey"`
		PreferMode      store.DeliveryMode `json:"preferMode"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	plan, err := s.svc.PreparePickupDelivery(r.Context(), p, r.PathValue("code"), req.TargetPath, req.RelPath, purpose, req.PreferMode, req.ClientPublicKey)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toDeliveryPlan(plan))
}

func (s *Server) handleListDirectLinks(w http.ResponseWriter, r *http.Request) {
	if !s.svc.Settings.Runtime(r.Context()).Site.DirectLinkEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.svc.ListDirectLinks(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	quota, err := s.svc.GetDirectLinkQuotaSummary(r.Context(), p, items)
	if err != nil {
		writeErr(w, err)
		return
	}
	limit := clampLimit(r.URL.Query().Get("limit"), 100, 500)
	offset := clampOffset(r.URL.Query().Get("offset"))
	page := paginateSlice(items, limit, offset)
	out := make([]map[string]any, 0, len(page))
	for _, it := range page {
		out = append(out, toDirectLink(p, it))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": out,
		"quota": quota,
	})
}

func (s *Server) handleCreateDirectLink(w http.ResponseWriter, r *http.Request) {
	if !s.svc.Settings.Runtime(r.Context()).Site.DirectLinkEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path               string `json:"path"`
		ExpiresAt          int64  `json:"expiresAt"`
		MaxHits            int64  `json:"maxHits"`
		MaxBytesPerIPDaily int64  `json:"maxBytesPerIpDaily"`
		ExpiresInSec       *int64 `json:"expiresInSec"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.ExpiresAt < 0 || req.MaxHits < 0 || req.MaxBytesPerIPDaily < 0 {
		writeErr(w, fmt.Errorf("%w: 有效期、次数上限与单 IP 流量上限不得为负", service.ErrBadRequest))
		return
	}
	var maxD *int64
	if req.MaxHits > 0 {
		maxD = store.Int64Ptr(req.MaxHits)
	}
	var maxIPDaily *int64
	if req.MaxBytesPerIPDaily > 0 {
		maxIPDaily = store.Int64Ptr(req.MaxBytesPerIPDaily)
	}
	expSec := req.ExpiresInSec
	if expSec == nil && req.ExpiresAt > 0 {
		diff := req.ExpiresAt - time.Now().Unix()
		if diff <= 0 {
			writeErr(w, fmt.Errorf("%w: expiresAt 必须大于当前时间", service.ErrBadRequest))
			return
		}
		expSec = store.Int64Ptr(diff)
	}
	dl, err := s.svc.CreateDirectLink(r.Context(), p, req.Path, maxD, maxIPDaily, expSec)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"link": toDirectLink(p, dl),
	})
}

func (s *Server) handleUpdateDirectLink(w http.ResponseWriter, r *http.Request) {
	if !s.svc.Settings.Runtime(r.Context()).Site.DirectLinkEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path               *string `json:"path"`
		Disabled           *bool   `json:"disabled"`
		MaxHits            *int64  `json:"maxHits"`
		MaxBytesPerIPDaily *int64  `json:"maxBytesPerIpDaily"`
		ExpiresAt          *int64  `json:"expiresAt"`
		ExpiresInSec       *int64  `json:"expiresInSec"`
		ExpectUpdatedAt    int64   `json:"expectUpdatedAt"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	in := service.UpdateDirectLinkInput{
		Path:            req.Path,
		ExpectUpdatedAt: req.ExpectUpdatedAt,
	}
	if req.Disabled != nil {
		en := !*req.Disabled
		in.Enabled = &en
	}
	if req.MaxHits != nil {
		if *req.MaxHits < 0 {
			writeErr(w, fmt.Errorf("%w: maxHits 不得为负", service.ErrBadRequest))
			return
		}
		in.MaxDownloadsSet = true
		if *req.MaxHits == 0 {
			in.MaxDownloads = nil
		} else {
			in.MaxDownloads = req.MaxHits
		}
	}
	if req.MaxBytesPerIPDaily != nil {
		if *req.MaxBytesPerIPDaily < 0 {
			writeErr(w, fmt.Errorf("%w: maxBytesPerIpDaily 不得为负", service.ErrBadRequest))
			return
		}
		in.MaxBytesPerIPDailySet = true
		if *req.MaxBytesPerIPDaily == 0 {
			in.MaxBytesPerIPDaily = nil
		} else {
			in.MaxBytesPerIPDaily = req.MaxBytesPerIPDaily
		}
	}
	if req.ExpiresAt != nil {
		if *req.ExpiresAt < 0 {
			writeErr(w, fmt.Errorf("%w: expiresAt 不得为负", service.ErrBadRequest))
			return
		}
		in.ExpiresAtSet = true
		if *req.ExpiresAt == 0 {
			in.ExpiresAt = nil
		} else {
			if *req.ExpiresAt <= time.Now().Unix() {
				writeErr(w, fmt.Errorf("%w: expiresAt 必须大于当前时间", service.ErrBadRequest))
				return
			}
			in.ExpiresAt = req.ExpiresAt
		}
	} else if req.ExpiresInSec != nil {
		if *req.ExpiresInSec < 0 {
			writeErr(w, fmt.Errorf("%w: expiresInSec 不得为负", service.ErrBadRequest))
			return
		}
		in.ExpiresAtSet = true
		if *req.ExpiresInSec == 0 {
			in.ExpiresAt = nil
		} else {
			in.ExpiresAt = store.Int64Ptr(time.Now().Unix() + *req.ExpiresInSec)
		}
	}
	dl, err := s.svc.UpdateDirectLink(r.Context(), p, r.PathValue("id"), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"link": toDirectLink(p, dl),
	})
}

func (s *Server) handleDeleteDirectLink(w http.ResponseWriter, r *http.Request) {
	if !s.svc.Settings.Runtime(r.Context()).Site.DirectLinkEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeleteDirectLink(r.Context(), p, r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleDirectLinkTarget(w http.ResponseWriter, r *http.Request) {
	if !s.svc.Settings.Runtime(r.Context()).Site.DirectLinkEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	dl, err := s.svc.GetDirectLinkForCaller(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": p.RelativeWorkspacePath(dl.LogicalPath),
	})
}

func (s *Server) handleNodeDirectLinks(w http.ResponseWriter, r *http.Request) {
	if !s.svc.Settings.Runtime(r.Context()).Site.DirectLinkEnabled {
		writeErr(w, service.ErrNotFound)
		return
	}
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var checksums []string
	for _, raw := range strings.Split(r.URL.Query().Get("checksums"), ",") {
		if t := strings.TrimSpace(raw); t != "" {
			checksums = append(checksums, t)
		}
	}
	items, err := s.svc.ListDirectLinksByChecksums(r.Context(), p, checksums)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		out = append(out, toDirectLink(p, it))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) handleDirectLinkServe(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.ServeDirectLink(r.Context(), r.PathValue("token"), s.realIP(r), w, r); err != nil {
		writeErr(w, err)
	}
}
