package httpapi

import (
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/store"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/vpath"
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
	cleanPath, err := vpath.Normalize(parent)
	if err != nil {
		writeErr(w, fmt.Errorf("%w: %v", service.ErrBadRequest, err))
		return
	}
	nodes, err := s.svc.ListNodes(r.Context(), p, cleanPath)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":  cleanPath,
		"items": nonNilSlice(nodes),
	})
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
	nodeStatus := 1
	if f != nil && f.Status != store.FileNormal {
		nodeStatus = 2
	}
	nodeView := map[string]any{
		"userId":     n.UserID,
		"path":       n.LogicalPath,
		"nodeType":   n.NodeType,
		"name":       n.Name,
		"parentPath": n.ParentPath,
		"size":       n.SizePlain,
		"mtime":      n.Mtime,
		"createdAt":  n.CreatedAt,
		"nodeStatus": nodeStatus,
	}
	if n.FileChecksum != "" {
		nodeView["checksum"] = n.FileChecksum
	}
	resp := map[string]any{"node": nodeView}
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
	writeJSON(w, http.StatusOK, nonNilSlice(nodes))
}

func (s *Server) handleFSStats(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	rawPath := r.URL.Query().Get("path")
	if rawPath == "" {
		rawPath = "/"
	}
	cleanPath, err := vpath.Normalize(rawPath)
	if err != nil {
		writeErr(w, fmt.Errorf("%w: %v", service.ErrBadRequest, err))
		return
	}
	files, folders, totalBytes, err := s.svc.NodeStats(r.Context(), p, cleanPath)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    cleanPath,
		"files":   files,
		"folders": folders,
		"bytes":   totalBytes,
	})
}

func (s *Server) handleFSMkdir(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path       string `json:"path"`
		ParentPath string `json:"parentPath"`
		Name       string `json:"name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	target := strings.TrimSpace(req.Path)
	if target == "" && strings.TrimSpace(req.Name) != "" {
		parent := strings.TrimSpace(req.ParentPath)
		if parent == "" {
			parent = "/"
		}
		joined, jerr := vpath.Join(parent, strings.TrimSpace(req.Name))
		if jerr != nil {
			writeErr(w, fmt.Errorf("%w: %v", service.ErrBadRequest, jerr))
			return
		}
		target = joined
	}
	n, err := s.svc.CreateFolder(r.Context(), p, target)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"node": n})
}

func (s *Server) handleFSRename(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path    string `json:"path"`
		NewName string `json:"newName"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	srcNorm, err := vpath.Normalize(req.Path)
	if err != nil || srcNorm == "/" {
		writeErr(w, fmt.Errorf("%w: 无效的目标路径", service.ErrBadRequest))
		return
	}
	cleanName, err := vpath.ValidateName(req.NewName)
	if err != nil {
		writeErr(w, fmt.Errorf("%w: %v", service.ErrBadRequest, err))
		return
	}
	dstNorm, err := vpath.Join(vpath.Parent(srcNorm), cleanName)
	if err != nil {
		writeErr(w, fmt.Errorf("%w: %v", service.ErrBadRequest, err))
		return
	}
	if err := s.svc.MoveNode(r.Context(), p, srcNorm, dstNorm); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": dstNorm})
}

func (s *Server) handleFSMove(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path       string `json:"path"`
		DestParent string `json:"destParent"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	srcNorm, err := vpath.Normalize(strings.TrimSpace(req.Path))
	if err != nil || srcNorm == "/" {
		writeErr(w, fmt.Errorf("%w: 无效的源路径", service.ErrBadRequest))
		return
	}
	destParent := strings.TrimSpace(req.DestParent)
	if destParent == "" {
		destParent = "/"
	}
	dst, err := vpath.Join(destParent, vpath.Base(srcNorm))
	if err != nil {
		writeErr(w, fmt.Errorf("%w: %v", service.ErrBadRequest, err))
		return
	}
	if err := s.svc.MoveNode(r.Context(), p, srcNorm, dst); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": dst, "moved": true})
}

func (s *Server) handleFSDelete(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	batch, err := s.svc.DeleteNode(r.Context(), p, req.Path)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"batch": batch,
	})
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

	rt := s.svc.Settings.Runtime(r.Context())
	var maxFileBytes int64
	if rt.Upload.MaxFileBytes != nil && *rt.Upload.MaxFileBytes > 0 {
		maxFileBytes = *rt.Upload.MaxFileBytes
	}

	mediaType, _, ctErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if ctErr == nil && mediaType == "multipart/form-data" {
		if maxFileBytes > 0 {
			const overhead = 1 << 20
			limit := maxFileBytes
			if limit <= math.MaxInt64-overhead {
				limit += overhead
			} else {
				limit = math.MaxInt64
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeErr(w, err)
				return
			}
			writeErr(w, service.ErrBadRequest)
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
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
	if fileName == "" || r.ContentLength < 0 {
		writeErr(w, service.ErrBadRequest)
		return
	}
	if maxFileBytes > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, maxFileBytes)
	}
	node, err := s.svc.UploadDirect(r.Context(), p, parent, fileName, r.ContentLength, conflict, prefStorage, r.Body)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) handleUploadTasks(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	tasks, err := s.svc.ListActiveUploadTasks(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	items := make([]map[string]any, 0, len(tasks))
	for _, t := range tasks {
		items = append(items, map[string]any{
			"sessionId":     t.ID,
			"fileName":      t.TargetName,
			"state":         t.State,
			"message":       t.State,
			"error":         t.Error,
			"progressBytes": t.ReceivedBytes(),
			"totalBytes":    t.SizePlain,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleUploadInit(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Checksum       string `json:"checksum"`
		SizePlain      int64  `json:"sizePlain"`
		ParentPath     string `json:"parentPath"`
		Name           string `json:"name"`
		ConflictAction string `json:"conflictAction"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.svc.InitUpload(r.Context(), p, service.InitUploadRequest{
		ParentPath:     req.ParentPath,
		FileName:       strings.TrimSpace(req.Name),
		Size:           req.SizePlain,
		Checksum:       req.Checksum,
		ConflictAction: req.ConflictAction,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	if res.Deduplicated {
		writeJSON(w, http.StatusOK, map[string]any{
			"dedup": true,
			"node":  res.Node,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dedup":       false,
		"sessionId":   res.Task.ID,
		"chunkSize":   res.ChunkSize,
		"chunkTotal":  res.ChunkTotal,
		"received":    nonNilSlice(res.Task.ReceivedChunks()),
		"expiresAt":   res.Task.ExpiresAt,
		"concurrency": res.Concurrency,
	})
}

func (s *Server) handleUploadChunk(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	idx, err := strconv.Atoi(strings.TrimSpace(r.PathValue("index")))
	if err != nil || idx < 0 {
		writeErr(w, fmt.Errorf("%w: 分片序号不正确", service.ErrBadRequest))
		return
	}
	task, err := s.svc.UploadChunk(r.Context(), p, r.PathValue("session"), idx, r.Body)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionId": task.ID,
		"received":  nonNilSlice(task.ReceivedChunks()),
	})
}

func (s *Server) handleUploadComplete(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	sessionID := r.PathValue("session")
	node, err := s.svc.CompleteUpload(r.Context(), p, sessionID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionId":     sessionID,
		"fileName":      node.Name,
		"state":         "done",
		"message":       "done",
		"progressBytes": node.SizePlain,
		"totalBytes":    node.SizePlain,
		"node":          node,
	})
}

func (s *Server) handleUploadStatus(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	task, err := s.svc.GetUploadTaskForUser(r.Context(), p, r.PathValue("session"))
	if err != nil {
		writeErr(w, err)
		return
	}
	progressBytes := task.ReceivedBytes()
	resp := map[string]any{
		"sessionId":     task.ID,
		"fileName":      task.TargetName,
		"state":         task.State,
		"message":       task.State,
		"chunkSize":     task.ChunkSize,
		"chunkTotal":    task.ChunkTotal,
		"received":      nonNilSlice(task.ReceivedChunks()),
		"progressBytes": progressBytes,
		"totalBytes":    task.SizePlain,
		"expiresAt":     task.ExpiresAt,
	}
	if task.Error != "" {
		resp["error"] = task.Error
	}
	if task.State == "done" {
		resp["progressBytes"] = task.SizePlain
		targetPath, jerr := vpath.Join(task.TargetParentPath, task.TargetName)
		if jerr == nil {
			if node, _, serr := s.svc.StatNode(r.Context(), p, targetPath); serr == nil {
				resp["node"] = node
			}
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleUploadCancel(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.AbortUpload(r.Context(), p, r.PathValue("session")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleUploadResolve(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Checksum string `json:"checksum"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	node, err := s.svc.ResolveUploadChecksum(r.Context(), p, r.PathValue("session"), req.Checksum)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dedup": node != nil,
		"node":  node,
	})
}

func toDeliveryPlan(plan service.DeliveryPlan) map[string]any {
	out := map[string]any{
		"purpose":              plan.Purpose,
		"fileName":             plan.FileName,
		"mimeType":             plan.MimeType,
		"checksum":             plan.Checksum,
		"mode":                 plan.Mode,
		"contentForm":          plan.ContentForm,
		"ticketId":             plan.TicketID,
		"expiresAt":            plan.ExpiresAt,
		"plainSize":            plan.SizePlain,
		"reservedBytes":        plan.ReservedBytes,
		"settleUrl":            plan.SettleURL,
		"localDecryptMaxBytes": plan.LocalDecryptMaxBytes,
	}
	if plan.DirectURL != "" {
		out["url"] = plan.DirectURL
	}
	if plan.Mode != store.DeliveryDirect && plan.StreamURL != "" {
		out["streamUrl"] = plan.StreamURL
	}
	if plan.ContentForm == "ciphertext" && plan.KeyEnvelope != "" {
		out["encryption"] = map[string]any{
			"chunkLog2":   plan.ChunkLog2,
			"plainSize":   plan.SizePlain,
			"cipherSize":  plan.SizeWire,
			"noncePrefix": plan.NoncePrefix,
			"checksum":    plan.Checksum,
			"keyEnvelope": plan.KeyEnvelope,
		}
	}
	return out
}

func (s *Server) handleFSDownload(w http.ResponseWriter, r *http.Request) {
	s.handleFSDelivery(w, r, store.PurposeDownload)
}

func (s *Server) handleFSPreview(w http.ResponseWriter, r *http.Request) {
	s.handleFSDelivery(w, r, store.PurposePreview)
}

func (s *Server) handleFSDelivery(w http.ResponseWriter, r *http.Request, purpose store.Purpose) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req struct {
		Path            string             `json:"path"`
		ClientPublicKey string             `json:"clientPublicKey"`
		ClientIP        string             `json:"clientIp"`
		PreferMode      store.DeliveryMode `json:"preferMode"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	plan, err := s.svc.PrepareUserFileDelivery(r.Context(), p, req.Path, purpose, req.PreferMode, req.ClientPublicKey, req.ClientIP)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toDeliveryPlan(plan))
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
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	p, err := s.authn(r)
	if err != nil {
		p = service.Principal{IsGuest: true, IP: s.realIP(r)}
	}
	if _, err := s.svc.SettleTicket(r.Context(), p, req.TicketID, req.Bytes, s.realIP(r)); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "settled": true})
}

func (s *Server) handleListArchive(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	items, err := s.svc.ListArchiveBatches(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	limit := clampLimit(r.URL.Query().Get("limit"), 100, 500)
	offset := clampOffset(r.URL.Query().Get("offset"))
	page := paginateSlice(items, limit, offset)
	writeJSON(w, http.StatusOK, map[string]any{
		"items": page,
		"total": len(items),
	})
}

func (s *Server) handleRestoreArchive(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if err := s.svc.RestoreArchiveBatch(r.Context(), p, id); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restored": id})
}

func (s *Server) handleClearArchive(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if err := s.svc.ClearArchiveBatch(r.Context(), p, id); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cleared": id})
}

func (s *Server) handleClearAllArchive(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	cleared, err := s.svc.ClearAllArchive(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cleared": cleared})
}
