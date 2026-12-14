package httpapi

import (
	"net/http"
	"strconv"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func (s *Server) handleListMailDomains(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	domains, err := s.svc.ListAvailableMailDomains(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(domains))
}

func (s *Server) handleListMyMailAddresses(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	addrs, err := s.svc.ListMyMailAddresses(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(addrs))
}

func (s *Server) handleBindMailAddress(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		LocalPart string `json:"localPart"`
		Domain    string `json:"domain"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	addr, err := s.svc.BindMyMailAddress(r.Context(), p, req.LocalPart, req.Domain)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, addr)
}

func (s *Server) handleListMyUnbinds(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.svc.ListMyUnbindRequests(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNilSlice(items))
}

func (s *Server) handleRequestUnbind(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Address string `json:"address"`
		Reason  string `json:"reason"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.RequestUnbindMail(r.Context(), p, req.Address, req.Reason)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListMyMessages(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	status := q.Get("status")
	starred := q.Get("starred") == "1" || q.Get("starred") == "true"
	unread := q.Get("unread") == "1" || q.Get("unread") == "true"
	limit := clampLimit(q.Get("limit"), 50, 200)
	offset := clampOffset(q.Get("offset"))

	items, total, err := s.svc.ListMyMailbox(r.Context(), p, status, starred, unread, q.Get("address"), q.Get("q"), limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": nonNilSlice(items), "total": total})
}

func (s *Server) handleGetMyMessageDetail(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	detail, err := s.svc.GetMyMailDetail(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpdateMyMessage(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		IsRead    *bool   `json:"isRead"`
		IsStarred *bool   `json:"isStarred"`
		Status    *string `json:"status"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.UpdateMyMailboxFlags(r.Context(), p, r.PathValue("id"), req.IsRead, req.IsStarred, req.Status); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"updated": true})
}

func (s *Server) handleBatchUpdateArchivedMail(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		MessageIDs []string `json:"messageIds"`
		Action     string   `json:"action"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	updated, err := s.svc.BatchUpdateMyArchivedMail(r.Context(), p, req.MessageIDs, req.Action)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"updated": updated})
}

func (s *Server) handleClearArchivedMail(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Address string `json:"address"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	cleared, err := s.svc.ClearMyArchivedMail(r.Context(), p, req.Address)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"cleared": cleared})
}

func (s *Server) handleMailPartDelivery(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	partID, err := strconv.ParseInt(r.PathValue("partId"), 10, 64)
	if err != nil || partID <= 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	var req struct {
		Purpose         store.Purpose      `json:"purpose"`
		PreferMode      store.DeliveryMode `json:"preferMode"`
		ClientPublicKey string             `json:"clientPublicKey"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Purpose == "" {
		req.Purpose = store.PurposeDownload
	}
	plan, err := s.svc.PrepareMailPartDelivery(r.Context(), p, r.PathValue("id"), partID, req.Purpose, req.PreferMode, req.ClientPublicKey)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toDeliveryPlan(plan))
}

func (s *Server) handleMailPartSave(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	partID, err := strconv.ParseInt(r.PathValue("partId"), 10, 64)
	if err != nil || partID <= 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	var req struct {
		ParentPath     string `json:"parentPath"`
		ConflictAction string `json:"conflictAction"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.ParentPath == "" {
		req.ParentPath = "/"
	}
	node, err := s.svc.SaveMailPartToDrive(r.Context(), p, r.PathValue("id"), partID, req.ParentPath, req.ConflictAction)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}
