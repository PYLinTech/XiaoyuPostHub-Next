package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/auth"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/clientip"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/perm"
	"github.com/PYLinTech/XiaoyuPostHub-Next/internal/service"
)

const sessionCookieName = "xph_session"

type Server struct {
	svc *service.Service
	mux *http.ServeMux
	spa http.Handler
}

// New 构建 HTTP API + 可选 SPA 静态页处理链。
func New(svc *service.Service, spaHandler http.Handler) http.Handler {
	s := &Server{
		svc: svc,
		mux: http.NewServeMux(),
		spa: spaHandler,
	}
	s.registerRoutes()
	return s.withMiddleware(s.mux)
}

func (s *Server) registerRoutes() {
	// Setup / Auth / Announcements / API Keys
	s.mux.HandleFunc("GET /api/setup/status", s.handleSetupStatus)
	s.mux.HandleFunc("POST /api/setup", s.handleSetupAdmin)
	s.mux.HandleFunc("POST /api/auth/register", s.handleRegister)
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/auth/me", s.handleMe)
	s.mux.HandleFunc("PATCH /api/auth/profile", s.handleUpdateProfile)
	s.mux.HandleFunc("POST /api/auth/password", s.handleChangePassword)
	s.mux.HandleFunc("GET /api/announcements", s.handleListAnnouncements)
	s.mux.HandleFunc("POST /api/announcements/{id}/read", s.handleMarkAnnouncementRead)
	s.mux.HandleFunc("GET /api/apikeys", s.handleListAPIKeys)
	s.mux.HandleFunc("POST /api/apikeys", s.handleCreateAPIKey)
	s.mux.HandleFunc("DELETE /api/apikeys/{id}", s.handleDeleteAPIKey)
	s.mux.HandleFunc("GET /api/sdk/version", s.handleSDKVersion)

	// File System / Upload / 3-Mode Delivery / Archive
	s.mux.HandleFunc("GET /api/fs/list", s.handleFSList)
	s.mux.HandleFunc("GET /api/fs/stat", s.handleFSStat)
	s.mux.HandleFunc("GET /api/fs/search", s.handleFSSearch)
	s.mux.HandleFunc("POST /api/fs/mkdir", s.handleFSMkdir)
	s.mux.HandleFunc("POST /api/fs/move", s.handleFSMove)
	s.mux.HandleFunc("DELETE /api/fs/node", s.handleFSDelete)
	s.mux.HandleFunc("POST /api/fs/upload", s.handleFSDirectUpload)
	s.mux.HandleFunc("POST /api/fs/upload/init", s.handleFSUploadInit)
	s.mux.HandleFunc("PUT /api/fs/upload/{id}/chunk/{index}", s.handleFSUploadChunk)
	s.mux.HandleFunc("POST /api/fs/upload/{id}/complete", s.handleFSUploadComplete)
	s.mux.HandleFunc("DELETE /api/fs/upload/{id}", s.handleFSUploadAbort)
	s.mux.HandleFunc("POST /api/fs/download-plan", s.handleFSDownloadPlan)
	s.mux.HandleFunc("POST /api/fs/preview-plan", s.handleFSPreviewPlan)
	s.mux.HandleFunc("GET /api/fs/stream", s.handleFSStream)
	s.mux.HandleFunc("HEAD /api/fs/stream", s.handleFSStream)
	s.mux.HandleFunc("POST /api/fs/settle", s.handleFSSettle)
	s.mux.HandleFunc("GET /api/archive", s.handleListArchive)
	s.mux.HandleFunc("POST /api/archive/{id}/restore", s.handleRestoreArchive)

	// Shares / Pickup Codes / Direct Links
	s.mux.HandleFunc("GET /api/shares", s.handleListShares)
	s.mux.HandleFunc("POST /api/shares", s.handleCreateShare)
	s.mux.HandleFunc("PATCH /api/shares/{id}", s.handleUpdateShare)
	s.mux.HandleFunc("DELETE /api/shares/{id}", s.handleDeleteShare)
	s.mux.HandleFunc("GET /api/shares/{id}/accesses", s.handleShareAccesses)
	s.mux.HandleFunc("POST /api/shares/{id}/pickup", s.handleCreatePickup)
	s.mux.HandleFunc("GET /api/shares/{id}/pickups", s.handleListPickups)
	s.mux.HandleFunc("DELETE /api/pickups/{code}", s.handleDeletePickup)
	s.mux.HandleFunc("POST /api/s/{id}/open", s.handleOpenShare)
	s.mux.HandleFunc("POST /api/s/{id}/delivery", s.handleShareDelivery)
	s.mux.HandleFunc("POST /api/p/{code}/resolve", s.handleResolvePickup)
	s.mux.HandleFunc("GET /api/direct-links", s.handleListDirectLinks)
	s.mux.HandleFunc("POST /api/direct-links", s.handleCreateDirectLink)
	s.mux.HandleFunc("PATCH /api/direct-links/{id}", s.handleUpdateDirectLink)
	s.mux.HandleFunc("DELETE /api/direct-links/{id}", s.handleDeleteDirectLink)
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
	s.mux.HandleFunc("POST /api/mail/messages/{id}/parts/{partId}/delivery", s.handleMailPartDelivery)
	s.mux.HandleFunc("POST /api/mail/messages/{id}/parts/{partId}/save", s.handleMailPartSave)

	// Admin: Multi-Storage Pools
	s.mux.HandleFunc("GET /api/admin/storages", s.handleAdminListStorages)
	s.mux.HandleFunc("POST /api/admin/storages", s.handleAdminCreateStorage)
	s.mux.HandleFunc("PATCH /api/admin/storages/{id}", s.handleAdminUpdateStorage)
	s.mux.HandleFunc("POST /api/admin/storages/{id}/default", s.handleAdminSetDefaultStorage)
	s.mux.HandleFunc("DELETE /api/admin/storages/{id}", s.handleAdminDeleteStorage)
	s.mux.HandleFunc("POST /api/admin/storages/{id}/probe", s.handleAdminProbeStorage)
	s.mux.HandleFunc("POST /api/admin/storages/probe", s.handleAdminProbeStorage)

	// Admin: Overview / Users / Groups / Files / Invites / Announcements / Mail / Traffic / Audit / Settings / DB
	s.mux.HandleFunc("GET /api/admin/overview", s.handleAdminOverview)
	s.mux.HandleFunc("GET /api/admin/users", s.handleAdminListUsers)
	s.mux.HandleFunc("POST /api/admin/users", s.handleAdminCreateUser)
	s.mux.HandleFunc("PATCH /api/admin/users/{id}", s.handleAdminUpdateUser)
	s.mux.HandleFunc("GET /api/admin/groups", s.handleAdminListGroups)
	s.mux.HandleFunc("PUT /api/admin/groups/{name}", s.handleAdminUpsertGroup)
	s.mux.HandleFunc("DELETE /api/admin/groups/{name}", s.handleAdminDeleteGroup)
	s.mux.HandleFunc("GET /api/admin/files", s.handleAdminListFiles)
	s.mux.HandleFunc("PATCH /api/admin/files/{checksum}/status", s.handleAdminUpdateFileStatus)
	s.mux.HandleFunc("DELETE /api/admin/files/{checksum}", s.handleAdminPurgeFile)
	s.mux.HandleFunc("GET /api/admin/archive", s.handleAdminListArchive)
	s.mux.HandleFunc("POST /api/admin/archive/{id}/restore", s.handleAdminRestoreArchive)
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
	s.mux.HandleFunc("GET /api/admin/traffic/daily", s.handleAdminTrafficDaily)
	s.mux.HandleFunc("GET /api/admin/traffic/logs", s.handleAdminTrafficLogs)
	s.mux.HandleFunc("GET /api/admin/audit", s.handleAdminAuditLogs)
	s.mux.HandleFunc("GET /api/admin/settings", s.handleAdminGetSettings)
	s.mux.HandleFunc("PUT /api/admin/settings", s.handleAdminSetSettings)
	s.mux.HandleFunc("POST /api/admin/settings/reset", s.handleAdminResetSetting)
	s.mux.HandleFunc("GET /api/admin/database/stats", s.handleAdminDBStats)
	s.mux.HandleFunc("POST /api/admin/database/checkpoint", s.handleAdminDBCheckpoint)
	s.mux.HandleFunc("POST /api/admin/database/integrity", s.handleAdminDBIntegrity)
	s.mux.HandleFunc("POST /api/admin/database/optimize", s.handleAdminDBOptimize)

	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeErr(w, service.ErrNotFound)
	})
	if s.spa != nil {
		s.mux.Handle("/", s.spa)
	}
}

func (s *Server) withMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			rt := s.svc.Settings.Runtime(r.Context())
			isSDK := strings.HasPrefix(r.URL.Path, "/api/sdk/") || strings.HasPrefix(extractToken(r), auth.APIKeyPrefix)
			allowed := false
			var origins []string
			if isSDK && rt.CORS.SDKEnabled {
				origins = rt.CORS.SDKOrigins
				allowed = matchOrigin(origin, origins)
			} else if !isSDK && rt.CORS.MainEnabled {
				origins = rt.CORS.MainOrigins
				allowed = matchOrigin(origin, origins)
			}
			if allowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Range")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS, HEAD")
				w.Header().Set("Access-Control-Expose-Headers", "Content-Range, Content-Length, Accept-Ranges, Content-Disposition")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func matchOrigin(origin string, allowList []string) bool {
	for _, a := range allowList {
		if a == "*" || strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(origin, "/")) {
			return true
		}
	}
	return false
}

func (s *Server) realIP(r *http.Request) string {
	rt := s.svc.Settings.Runtime(r.Context())
	trusted, _ := clientip.Parse(rt.Auth.TrustedProxies)
	addr := clientip.Extract(r, trusted)
	if !addr.IsValid() {
		return ""
	}
	return addr.String()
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

func (s *Server) requireAdminPerm(w http.ResponseWriter, r *http.Request, bit perm.Bit) (service.Principal, bool) {
	p, ok := s.requireUser(w, r)
	if !ok {
		return p, false
	}
	if p.APIKeyID != "" {
		writeErr(w, service.ErrForbidden)
		return service.Principal{}, false
	}
	if !p.HasPerm(bit) {
		writeErr(w, service.ErrForbidden)
		return service.Principal{}, false
	}
	return p, true
}

type apiResp struct {
	OK    bool      `json:"ok"`
	Data  any       `json:"data,omitempty"`
	Error *apiError `json:"error,omitempty"`
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiResp{OK: true, Data: data})
}

func writeErr(w http.ResponseWriter, err error) {
	status, code := mapError(err)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(apiResp{
		OK:    false,
		Error: &apiError{Code: code, Message: err.Error()},
	})
}

func mapError(err error) (int, string) {
	switch {
	case errors.Is(err, service.ErrUnauthorized):
		return http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, service.ErrForbidden):
		return http.StatusForbidden, "forbidden"
	case errors.Is(err, service.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, service.ErrConflict):
		return http.StatusConflict, "conflict"
	case errors.Is(err, service.ErrBadRequest):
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

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20))
	if err := dec.Decode(dst); err != nil {
		return service.ErrBadRequest
	}
	return nil
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expUnix int64) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  time.Unix(expUnix, 0),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}
