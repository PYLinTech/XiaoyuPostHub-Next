package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/clientip"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/settings"
)

const sessionCookieName = "xph_session"

type Server struct {
	svc       *service.Service
	mux       *http.ServeMux
	spa       http.Handler
	startedAt int64
}

// New 构建 HTTP API + 可选 SPA 静态页处理链。
func New(svc *service.Service, spaHandler http.Handler) http.Handler {
	s := &Server{
		svc:       svc,
		mux:       http.NewServeMux(),
		spa:       spaHandler,
		startedAt: time.Now().Unix(),
	}
	s.registerRoutes()
	return s.withMiddleware(s.mux)
}

func (s *Server) registerRoutes() {
	// Setup / Auth / Announcements / API Keys
	s.mux.HandleFunc("GET /api/setup/status", s.handleSetupStatus)
	s.mux.HandleFunc("POST /api/setup/validate", s.handleSetupValidate)
	s.mux.HandleFunc("POST /api/setup", s.handleSetupAdmin)
	s.mux.HandleFunc("POST /api/auth/register", s.handleRegister)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/auth/profile", s.handleProfile)
	s.mux.HandleFunc("PATCH /api/auth/profile", s.handleUpdateProfile)
	s.mux.HandleFunc("POST /api/auth/password", s.handleChangePassword)
	s.mux.HandleFunc("GET /api/announcements", s.handleListAnnouncements)
	s.mux.HandleFunc("POST /api/announcements/{id}/read", s.handleMarkAnnouncementRead)
	s.mux.HandleFunc("GET /api/api-keys", s.handleListAPIKeys)
	s.mux.HandleFunc("POST /api/api-keys", s.handleCreateAPIKey)
	s.mux.HandleFunc("GET /api/api-keys/sdk", s.handleAPIKeySDK)
	s.mux.HandleFunc("PATCH /api/api-keys/{id}", s.handleUpdateAPIKey)
	s.mux.HandleFunc("DELETE /api/api-keys/{id}", s.handleDeleteAPIKey)
	s.mux.HandleFunc("GET /api/sdk/version", s.handleSDKVersion)
	s.mux.HandleFunc("GET /api/healthz", s.handleHealthz)

	// File System / Upload / 3-Mode Delivery / Archive
	s.mux.HandleFunc("GET /api/fs/list", s.handleFSList)
	s.mux.HandleFunc("GET /api/fs/stat", s.handleFSStat)
	s.mux.HandleFunc("GET /api/fs/stats", s.handleFSStats)
	s.mux.HandleFunc("GET /api/fs/search", s.handleFSSearch)
	s.mux.HandleFunc("POST /api/fs/mkdir", s.handleFSMkdir)
	s.mux.HandleFunc("POST /api/fs/rename", s.handleFSRename)
	s.mux.HandleFunc("POST /api/fs/move", s.handleFSMove)
	s.mux.HandleFunc("POST /api/fs/delete", s.handleFSDelete)
	s.mux.HandleFunc("POST /api/fs/upload", s.handleFSDirectUpload)
	s.mux.HandleFunc("GET /api/upload/tasks", s.handleUploadTasks)
	s.mux.HandleFunc("POST /api/upload/init", s.handleUploadInit)
	s.mux.HandleFunc("PUT /api/upload/{session}/chunk/{index}", s.handleUploadChunk)
	s.mux.HandleFunc("POST /api/upload/{session}/complete", s.handleUploadComplete)
	s.mux.HandleFunc("GET /api/upload/{session}", s.handleUploadStatus)
	s.mux.HandleFunc("POST /api/upload/{session}/cancel", s.handleUploadCancel)
	s.mux.HandleFunc("POST /api/upload/{session}/resolve", s.handleUploadResolve)
	s.mux.HandleFunc("POST /api/fs/download", s.handleFSDownload)
	s.mux.HandleFunc("POST /api/fs/preview", s.handleFSPreview)
	s.mux.HandleFunc("GET /api/fs/stream", s.handleFSStream)
	s.mux.HandleFunc("HEAD /api/fs/stream", s.handleFSStream)
	s.mux.HandleFunc("POST /api/fs/settle", s.handleFSSettle)
	s.mux.HandleFunc("GET /api/archive", s.handleListArchive)
	s.mux.HandleFunc("POST /api/archive/clear-all", s.handleClearAllArchive)
	s.mux.HandleFunc("POST /api/archive/{id}/clear", s.handleClearArchive)
	s.mux.HandleFunc("POST /api/archive/{id}/restore", s.handleRestoreArchive)

	// Cloud Download
	s.mux.HandleFunc("POST /api/cloud-download", s.handleCloudDownloadCreate)
	s.mux.HandleFunc("GET /api/cloud-download", s.handleCloudDownloadList)
	s.mux.HandleFunc("GET /api/cloud-download/{id}", s.handleCloudDownloadGet)
	s.mux.HandleFunc("POST /api/cloud-download/{id}/cancel", s.handleCloudDownloadCancel)
	s.mux.HandleFunc("POST /api/cloud-download/{id}/retry", s.handleCloudDownloadRetry)
	s.mux.HandleFunc("DELETE /api/cloud-download/{id}", s.handleCloudDownloadDelete)

	// Shares / Pickup Codes / Direct Links
	s.mux.HandleFunc("GET /api/share", s.handleListShares)
	s.mux.HandleFunc("POST /api/share", s.handleCreateShare)
	s.mux.HandleFunc("PATCH /api/share/{id}", s.handleUpdateShare)
	s.mux.HandleFunc("DELETE /api/share/{id}", s.handleDeleteShare)
	s.mux.HandleFunc("GET /api/share/{id}/accesses", s.handleShareAccesses)
	s.mux.HandleFunc("POST /api/share/{id}/pickup", s.handleCreatePickup)
	s.mux.HandleFunc("GET /api/share/{id}/pickup", s.handleListPickups)
	s.mux.HandleFunc("DELETE /api/pickup/{code}", s.handleDeletePickup)
	s.mux.HandleFunc("POST /api/s/{id}/resolve", s.handleShareResolve)
	s.mux.HandleFunc("POST /api/s/{id}/list", s.handleShareList)
	s.mux.HandleFunc("POST /api/s/{id}/download", s.handleShareDownload)
	s.mux.HandleFunc("POST /api/s/{id}/preview", s.handleSharePreview)
	s.mux.HandleFunc("POST /api/p/{code}/resolve", s.handleResolvePickup)
	s.mux.HandleFunc("POST /api/p/{code}/download", s.handlePickupDownload)
	s.mux.HandleFunc("POST /api/p/{code}/preview", s.handlePickupPreview)
	s.mux.HandleFunc("GET /api/direct-link", s.handleListDirectLinks)
	s.mux.HandleFunc("POST /api/direct-link", s.handleCreateDirectLink)
	s.mux.HandleFunc("GET /api/direct-link/nodes", s.handleNodeDirectLinks)
	s.mux.HandleFunc("GET /api/direct-link/{id}/target", s.handleDirectLinkTarget)
	s.mux.HandleFunc("PATCH /api/direct-link/{id}", s.handleUpdateDirectLink)
	s.mux.HandleFunc("DELETE /api/direct-link/{id}", s.handleDeleteDirectLink)
	s.mux.HandleFunc("GET /d/{token}", s.handleDirectLinkServe)
	s.mux.HandleFunc("HEAD /d/{token}", s.handleDirectLinkServe)

	// Webmail
	s.mux.HandleFunc("GET /api/mail/domains", s.handleListMailDomains)
	s.mux.HandleFunc("GET /api/mail/addresses", s.handleListMyMailAddresses)
	s.mux.HandleFunc("POST /api/mail/addresses", s.handleBindMailAddress)
	s.mux.HandleFunc("GET /api/mail/unbind-requests", s.handleListMyUnbinds)
	s.mux.HandleFunc("POST /api/mail/unbind-requests", s.handleRequestUnbind)
	s.mux.HandleFunc("GET /api/mail/messages", s.handleListMyMessages)
	s.mux.HandleFunc("GET /api/mail/messages/{id}", s.handleGetMyMessageDetail)
	s.mux.HandleFunc("PATCH /api/mail/messages/{id}", s.handleUpdateMyMessage)
	s.mux.HandleFunc("POST /api/mail/messages/batch", s.handleBatchUpdateArchivedMail)
	s.mux.HandleFunc("POST /api/mail/messages/archived/clear", s.handleClearArchivedMail)
	s.mux.HandleFunc("POST /api/mail/messages/{id}/parts/{partId}/delivery", s.handleMailPartDelivery)
	s.mux.HandleFunc("POST /api/mail/messages/{id}/parts/{partId}/save", s.handleMailPartSave)

	// Admin: Multi-Storage Pools
	s.mux.HandleFunc("GET /api/admin/storages/providers", s.handleAdminListObjectProviders)
	s.mux.HandleFunc("GET /api/admin/storages", s.handleAdminListStorages)
	s.mux.HandleFunc("POST /api/admin/storages", s.handleAdminCreateStorage)
	s.mux.HandleFunc("PATCH /api/admin/storages/{id}", s.handleAdminUpdateStorage)
	s.mux.HandleFunc("POST /api/admin/storages/{id}/default", s.handleAdminSetDefaultStorage)
	s.mux.HandleFunc("DELETE /api/admin/storages/{id}", s.handleAdminDeleteStorage)
	s.mux.HandleFunc("POST /api/admin/storages/{id}/probe", s.handleAdminProbeStorage)
	s.mux.HandleFunc("POST /api/admin/storages/probe", s.handleAdminProbeStorage)
	s.mux.HandleFunc("GET /api/admin/upload-cache", s.handleAdminGetUploadCache)
	s.mux.HandleFunc("PUT /api/admin/upload-cache", s.handleAdminUpdateUploadCache)
	s.mux.HandleFunc("POST /api/admin/upload-cache/retry", s.handleAdminRetryUploadCache)

	// Admin: Overview / Users / Groups / Files / Invites / Announcements / Mail / Traffic / Audit / Settings / DB
	s.mux.HandleFunc("GET /api/admin/overview", s.handleAdminOverview)
	s.mux.HandleFunc("GET /api/admin/users", s.handleAdminListUsers)
	s.mux.HandleFunc("POST /api/admin/users", s.handleAdminCreateUser)
	s.mux.HandleFunc("PATCH /api/admin/users/{id}", s.handleAdminUpdateUser)
	s.mux.HandleFunc("GET /api/admin/groups", s.handleAdminListGroups)
	s.mux.HandleFunc("PUT /api/admin/groups/{name}", s.handleAdminUpsertGroup)
	s.mux.HandleFunc("DELETE /api/admin/groups/{name}", s.handleAdminDeleteGroup)
	s.mux.HandleFunc("GET /api/admin/files", s.handleAdminListFiles)
	s.mux.HandleFunc("GET /api/admin/files/object-migration", s.handleAdminObjectMigration)
	s.mux.HandleFunc("POST /api/admin/files/object-migration", s.handleAdminObjectMigration)
	s.mux.HandleFunc("GET /api/admin/files/object-migration/pending", s.handleAdminPendingObjectMigrations)
	s.mux.HandleFunc("GET /api/admin/files/empty-folders", s.handleAdminEmptyFolders)
	s.mux.HandleFunc("POST /api/admin/files/empty-folders", s.handleAdminEmptyFolders)
	s.mux.HandleFunc("PATCH /api/admin/files/{checksum}/status", s.handleAdminUpdateFileStatus)
	s.mux.HandleFunc("DELETE /api/admin/files/{checksum}", s.handleAdminPurgeFile)
	s.mux.HandleFunc("GET /api/admin/archive", s.handleAdminListArchive)
	s.mux.HandleFunc("POST /api/admin/archive/purge-all", s.handleAdminPurgeAllArchive)
	s.mux.HandleFunc("GET /api/admin/invites", s.handleAdminListInvites)
	s.mux.HandleFunc("POST /api/admin/invites", s.handleAdminCreateInvite)
	s.mux.HandleFunc("PATCH /api/admin/invites/{id}", s.handleAdminUpdateInvite)
	s.mux.HandleFunc("DELETE /api/admin/invites/{id}", s.handleAdminDeleteInvite)
	s.mux.HandleFunc("GET /api/admin/announcements", s.handleAdminListAnnouncements)
	s.mux.HandleFunc("POST /api/admin/announcements", s.handleAdminCreateAnnouncement)
	s.mux.HandleFunc("PATCH /api/admin/announcements/{id}", s.handleAdminUpdateAnnouncement)
	s.mux.HandleFunc("DELETE /api/admin/announcements/{id}", s.handleAdminDeleteAnnouncement)
	s.mux.HandleFunc("GET /api/admin/mail/domains", s.handleAdminListMailDomains)
	s.mux.HandleFunc("POST /api/admin/mail/domains", s.handleAdminCreateMailDomain)
	s.mux.HandleFunc("DELETE /api/admin/mail/domains/{domain}", s.handleAdminDeleteMailDomain)
	s.mux.HandleFunc("GET /api/admin/mail/group-domains", s.handleAdminListGroupMailDomains)
	s.mux.HandleFunc("PUT /api/admin/mail/group-domains", s.handleAdminSetGroupMailDomain)
	s.mux.HandleFunc("GET /api/admin/mail/addresses", s.handleAdminListMailAddresses)
	s.mux.HandleFunc("PATCH /api/admin/mail/addresses", s.handleAdminUpdateMailAddress)
	s.mux.HandleFunc("GET /api/admin/mail/unbind-requests", s.handleAdminListUnbinds)
	s.mux.HandleFunc("POST /api/admin/mail/unbind-requests/{id}/review", s.handleAdminReviewUnbind)
	s.mux.HandleFunc("GET /api/admin/mail/inbound-logs", s.handleAdminListMailInboundLogs)
	s.mux.HandleFunc("GET /api/admin/mail/trash", s.handleAdminListMailTrash)
	s.mux.HandleFunc("DELETE /api/admin/mail/trash/{id}", s.handleAdminPurgeMailTrash)
	s.mux.HandleFunc("POST /api/admin/mail/trash/purge-all", s.handleAdminPurgeAllMailTrash)
	s.mux.HandleFunc("GET /api/admin/traffic/daily", s.handleAdminTrafficDaily)
	s.mux.HandleFunc("GET /api/admin/traffic/logs", s.handleAdminTrafficLogs)
	s.mux.HandleFunc("GET /api/admin/audit", s.handleAdminAuditLogs)
	s.mux.HandleFunc("GET /api/admin/settings", s.handleAdminGetSettings)
	s.mux.HandleFunc("PUT /api/admin/settings", s.handleAdminSetSettings)
	s.mux.HandleFunc("POST /api/admin/settings/reset", s.handleAdminResetSetting)
	s.mux.HandleFunc("GET /api/admin/crypto/keys", s.handleAdminGetCryptoKeys)
	s.mux.HandleFunc("POST /api/admin/crypto/keys", s.handleAdminAddCryptoKey)
	s.mux.HandleFunc("PUT /api/admin/crypto/keys/{id}", s.handleAdminReplaceCryptoKey)
	s.mux.HandleFunc("DELETE /api/admin/crypto/keys/{id}", s.handleAdminDeleteCryptoKey)
	s.mux.HandleFunc("GET /api/admin/database/stats", s.handleAdminDBStats)
	s.mux.HandleFunc("POST /api/admin/database/checkpoint", s.handleAdminDBCheckpoint)
	s.mux.HandleFunc("POST /api/admin/database/integrity", s.handleAdminDBIntegrity)
	s.mux.HandleFunc("POST /api/admin/database/optimize", s.handleAdminDBOptimize)

	// Client-only Service Worker stream namespace (must never fall through to SPA)
	s.mux.HandleFunc("/__xph_stream/", s.handleClientStreamNamespace)
	s.mux.HandleFunc("/__xph_stream", s.handleClientStreamNamespace)

	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeErr(w, service.ErrNotFound)
	})
	if s.spa != nil {
		s.mux.Handle("/", s.spa)
	}
}

func (s *Server) handleClientStreamNamespace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusNotFound)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write([]byte("Not Found"))
}

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			rt := s.svc.Settings.Runtime(r.Context())
			w.Header().Add("Vary", "Origin")
			tok := extractToken(r)
			isSDK := strings.HasPrefix(r.URL.Path, "/api/sdk/") || auth.IsAPIKeyToken(tok)
			isSDKPreflight := !isSDK && r.Method == http.MethodOptions && headerContainsToken(r.Header.Values("Access-Control-Request-Headers"), "authorization")

			matched, wildcard := false, false
			if isSDK {
				if rt.CORS.SDKEnabled {
					matched, wildcard = matchOrigin(origin, rt.CORS.SDKOrigins)
				}
			} else {
				if rt.CORS.MainEnabled {
					matched, wildcard = matchOrigin(origin, rt.CORS.MainOrigins)
				}
				if !matched && isSDKPreflight && rt.CORS.SDKEnabled {
					matched, wildcard = matchOrigin(origin, rt.CORS.SDKOrigins)
				}
			}
			if matched {
				if wildcard {
					w.Header().Set("Access-Control-Allow-Origin", "*")
				} else {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Access-Control-Allow-Credentials", "true")
				}
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Range")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS, HEAD")
				w.Header().Set("Access-Control-Expose-Headers", "Content-Range, Content-Length, Accept-Ranges, Content-Disposition")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if isMutatingMethod(r.Method) && origin != "" && !hasBearerAuth(r) && hasSessionCookie(r) {
			if !isAllowedCookieOrigin(origin, r.Host, s.svc.Settings.Runtime(r.Context())) {
				writeErr(w, service.ErrForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func headerContainsToken(vals []string, target string) bool {
	for _, v := range vals {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), target) {
				return true
			}
		}
	}
	return false
}

func hasBearerAuth(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")
}

func hasSessionCookie(r *http.Request) bool {
	c, err := r.Cookie(sessionCookieName)
	return err == nil && strings.TrimSpace(c.Value) != ""
}

func isAllowedCookieOrigin(origin, host string, rt settings.Runtime) bool {
	if u, err := url.Parse(origin); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		if strings.EqualFold(u.Host, host) {
			return true
		}
	}
	if rt.CORS.MainEnabled {
		for _, a := range rt.CORS.MainOrigins {
			if a != "*" && strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(origin, "/")) {
				return true
			}
		}
	}
	return false
}

func matchOrigin(origin string, allowList []string) (matched bool, wildcard bool) {
	hasWildcard := false
	for _, a := range allowList {
		if a == "*" {
			hasWildcard = true
			continue
		}
		if strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(origin, "/")) {
			return true, false
		}
	}
	if hasWildcard {
		return true, true
	}
	return false, false
}

func (s *Server) realIP(r *http.Request) string {
	rt := s.svc.Settings.Runtime(r.Context())
	addr := clientip.Extract(r, rt.Auth.TrustedProxyPrefixes)
	if !addr.IsValid() {
		return ""
	}
	return addr.String()
}

func (s *Server) isRequestSecure(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return false
	}
	rt := s.svc.Settings.Runtime(r.Context())
	return clientip.IsTrustedPeer(r.RemoteAddr, rt.Auth.TrustedProxyPrefixes)
}

func extractToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	if c, err := r.Cookie(sessionCookieName); err == nil {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func (s *Server) authn(r *http.Request) (service.Principal, error) {
	return s.svc.Authenticate(r.Context(), extractToken(r), s.realIP(r), r.UserAgent())
}

func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (service.Principal, bool) {
	p, err := s.authn(r)
	if err != nil {
		writeErr(w, err)
		return service.Principal{}, false
	}
	if p.IsGuest {
		writeErr(w, service.ErrUnauthorized)
		return service.Principal{}, false
	}
	return p, true
}

func (s *Server) requireSessionUser(w http.ResponseWriter, r *http.Request) (service.Principal, bool) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return p, false
	}
	if p.APIKeyID != "" {
		writeErr(w, service.ErrForbidden)
		return service.Principal{}, false
	}
	return p, true
}

func (s *Server) requireAdminPerm(w http.ResponseWriter, r *http.Request, bit perm.Bit) (service.Principal, bool) {
	p, ok := s.requireSessionUser(w, r)
	if !ok {
		return p, false
	}
	if !p.HasPerm(bit) {
		writeErr(w, service.ErrForbidden)
		return service.Principal{}, false
	}
	return p, true
}

func (s *Server) requireAnyAdminPerm(w http.ResponseWriter, r *http.Request, bits ...perm.Bit) (service.Principal, bool) {
	p, ok := s.requireSessionUser(w, r)
	if !ok {
		return p, false
	}
	for _, b := range bits {
		if p.HasPerm(b) {
			return p, true
		}
	}
	writeErr(w, service.ErrForbidden)
	return service.Principal{}, false
}

type apiResp struct {
	OK    bool      `json:"ok"`
	Data  any       `json:"data,omitempty"`
	Error *apiError `json:"error,omitempty"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiResp{OK: true, Data: data})
}

func writeErr(w http.ResponseWriter, err error) {
	status, code := mapError(err)
	msg := err.Error()
	detail := msg
	if status >= http.StatusInternalServerError {
		log.Printf("httpapi internal error (%s): %v", code, err)
		msg = "internal server error"
		detail = ""
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiResp{
		OK:    false,
		Error: &apiError{Code: code, Message: msg, Detail: detail},
	})
}

func mapError(err error) (int, string) {
	var maxBytesErr *http.MaxBytesError
	switch {
	case errors.As(err, &maxBytesErr):
		return http.StatusRequestEntityTooLarge, "payload_too_large"
	case errors.Is(err, service.ErrUnauthorized):
		return http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, service.ErrForbidden):
		return http.StatusForbidden, "forbidden"
	case errors.Is(err, service.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, service.ErrConflict):
		return http.StatusConflict, "conflict"
	case errors.Is(err, service.ErrBadRequest),
		errors.Is(err, settings.ErrUnknownKey),
		errors.Is(err, settings.ErrInvalidValue):
		return http.StatusBadRequest, "bad_request"
	case errors.Is(err, service.ErrQuotaExceeded):
		return http.StatusInsufficientStorage, "quota_exceeded"
	case errors.Is(err, service.ErrNoStorage):
		return http.StatusServiceUnavailable, "no_storage"
	case errors.Is(err, service.ErrDisabled):
		return http.StatusForbidden, "disabled"
	case errors.Is(err, service.ErrTooManyRequests):
		return http.StatusTooManyRequests, "too_many_requests"
	default:
		return http.StatusInternalServerError, "internal_error"
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	if err := dec.Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return err
		}
		return service.ErrBadRequest
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return service.ErrBadRequest
	}
	return nil
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil || r.Body == http.NoBody {
		return nil
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	err := dec.Decode(dst)
	if err == nil {
		var trailing any
		if tErr := dec.Decode(&trailing); tErr != io.EOF {
			return service.ErrBadRequest
		}
		return nil
	}
	if errors.Is(err, io.EOF) {
		return nil
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return err
	}
	return service.ErrBadRequest
}

func clampLimit(raw string, def, max int) int {
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}

func clampOffset(raw string) int {
	if raw == "" {
		return 0
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

func nonNilSlice[T any](in []T) []T {
	if in == nil {
		return []T{}
	}
	return in
}

func paginateSlice[T any](items []T, limit, offset int) []T {
	if offset >= len(items) {
		return []T{}
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return nonNilSlice(items[offset:end])
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expUnix int64) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  time.Unix(expUnix, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isRequestSecure(r),
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   s.isRequestSecure(r),
	})
}
