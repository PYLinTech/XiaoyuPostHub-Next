package httpapi

import (
	"io"
	"net/http"
	"strconv"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
)

func (s *Server) handleFSList(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	parent := r.URL.Query().Get("path")
	if parent == "" {
		parent = "/"
	}
	nodes, err := s.svc.ListNodes(r.Context(), p, parent)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nodes)
}

func (s *Server) handleFSStat(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	n, f, err := s.svc.StatNode(r.Context(), p, r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	resp := map[string]any{"node": n}
	if f != nil {
		resp["file"] = map[string]any{
			"checksum":  f.Checksum,
			"storageId": f.StorageID,
			"sizePlain": f.SizePlain,
			"sizeWire":  f.SizeWire,
			"status":    f.Status,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFSSearch(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	nodes, err := s.svc.SearchNodes(r.Context(), p, r.URL.Query().Get("q"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nodes)
}

func (s *Server) handleFSMkdir(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	n, err := s.svc.CreateFolder(r.Context(), p, req.Path)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, n)
}

func (s *Server) handleFSMove(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Src string `json:"src"`
		Dst string `json:"dst"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.svc.MoveNode(r.Context(), p, req.Src, req.Dst); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"moved": true})
}

func (s *Server) handleFSDelete(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	batch, err := s.svc.DeleteNode(r.Context(), p, r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

func (s *Server) handleFSDirectUpload(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	parent := r.URL.Query().Get("parentPath")
	if parent == "" {
		parent = "/"
	}
	conflict := r.URL.Query().Get("conflict")
	prefStorage := r.URL.Query().Get("storageId")

	if r.Header.Get("Content-Type") != "" && len(r.Header.Get("Content-Type")) >= 19 && r.Header.Get("Content-Type")[:19] == "multipart/form-data" {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeErr(w, service.ErrBadRequest)
			return
		}
		if v := r.FormValue("parentPath"); v != "" {
			parent = v
		}
		if v := r.FormValue("conflictAction"); v != "" {
			conflict = v
		}
		if v := r.FormValue("storageId"); v != "" {
			prefStorage = v
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			writeErr(w, service.ErrBadRequest)
			return
		}
		defer file.Close()
		node, err := s.svc.UploadDirect(r.Context(), p, parent, hdr.Filename, hdr.Size, conflict, prefStorage, file)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, node)
		return
	}

	fileName := r.URL.Query().Get("fileName")
	if fileName == "" {
		writeErr(w, service.ErrBadRequest)
		return
	}
	node, err := s.svc.UploadDirect(r.Context(), p, parent, fileName, r.ContentLength, conflict, prefStorage, io.Reader(r.Body))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) handleFSUploadInit(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req service.InitUploadRequest
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.InitUpload(r.Context(), p, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleFSUploadChunk(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	idx, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || idx < 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	task, err := s.svc.UploadChunk(r.Context(), p, r.PathValue("id"), idx, r.Body)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"taskId":   task.ID,
		"complete": task.HasAllChunks(),
		"missing":  task.MissingChunks(),
	})
}

func (s *Server) handleFSUploadComplete(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	node, err := s.svc.CompleteUpload(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) handleFSUploadAbort(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.AbortUpload(r.Context(), p, r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"aborted": true})
}

type deliveryPlanBody struct {
	Path       string                `json:"path"`
	PreferMode store.DeliveryMode    `json:"preferMode"`
	ClientJWK  *service.ClientRSAJWK `json:"clientJwk"`
}

func (s *Server) handleFSDownloadPlan(w http.ResponseWriter, r *http.Request) {
	s.handleFSPlan(w, r, store.PurposeDownload)
}

func (s *Server) handleFSPreviewPlan(w http.ResponseWriter, r *http.Request) {
	s.handleFSPlan(w, r, store.PurposePreview)
}

func (s *Server) handleFSPlan(w http.ResponseWriter, r *http.Request, purpose store.Purpose) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req deliveryPlanBody
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	plan, err := s.svc.PrepareUserFileDelivery(r.Context(), p, req.Path, purpose, req.PreferMode, req.ClientJWK)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

func (s *Server) handleFSStream(w http.ResponseWriter, r *http.Request) {
	ticket := r.URL.Query().Get("ticket")
	if ticket == "" {
		writeErr(w, service.ErrBadRequest)
		return
	}
	if err := s.svc.StreamTicket(r.Context(), ticket, s.realIP(r), w, r); err != nil {
		writeErr(w, err)
	}
}

func (s *Server) handleFSSettle(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TicketID string `json:"ticketId"`
		Bytes    int64  `json:"bytes"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	t, err := s.svc.SettleTicket(r.Context(), req.TicketID, req.Bytes, s.realIP(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleListArchive(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.svc.DB.ListArchiveBatches(r.Context(), p.User.ID, store.ArchiveStaged)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleRestoreArchive(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.RestoreArchiveBatch(r.Context(), p, r.PathValue("id"), false); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"restored": true})
}
