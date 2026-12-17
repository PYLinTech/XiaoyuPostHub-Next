package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
)

func (s *Server) handleCloudDownloadCreate(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	var req service.CreateCloudDownloadRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	view, err := s.svc.CreateCloudDownload(r.Context(), p, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": view})
}

func (s *Server) handleCloudDownloadList(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	status := strings.TrimSpace(q.Get("status"))
	if status == "" {
		status = "all"
	}
	limit := clampLimit(q.Get("limit"), 50, 200)
	offset := 0
	if rawOffset := q.Get("offset"); rawOffset != "" {
		v, err := strconv.Atoi(rawOffset)
		if err != nil || v < 0 {
			writeErr(w, fmt.Errorf("%w: offset 参数不合法", service.ErrBadRequest))
			return
		}
		offset = v
	}
	items, total, err := s.svc.ListCloudDownloads(r.Context(), p, status, limit, offset)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": nonNilSlice(items),
		"total": total,
	})
}

func (s *Server) handleCloudDownloadGet(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	view, err := s.svc.GetCloudDownload(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": view})
}

func (s *Server) handleCloudDownloadCancel(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	view, err := s.svc.CancelCloudDownload(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": view})
}

func (s *Server) handleCloudDownloadRetry(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	view, err := s.svc.RetryCloudDownload(r.Context(), p, r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": view})
}

func (s *Server) handleCloudDownloadDelete(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeleteCloudDownload(r.Context(), p, r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
