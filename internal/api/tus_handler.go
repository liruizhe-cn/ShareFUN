package api

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"

	"sharefun/internal/ratelimit"
	"sharefun/internal/storage"
)

// handleTus wraps embedded tusd/v2 UnroutedHandler with workspace/guest capability auth,
// master-switch enforcement, upload concurrency limiting, and per-chunk SHA-256 propagation.
func (s *Server) handleTus(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		s.TusHandler.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})).ServeHTTP(w, r)
		return
	}

	// Check explicit Guest auth headers BEFORE Admin cookie so a logged-in user can also use Guest upload links!
	hasExplicitGuestAuth := strings.TrimSpace(r.Header.Get("X-ShareFun-Guest-Session")) != "" ||
		strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ")

	var auth storage.UploadAuth
	if !hasExplicitGuestAuth {
		adminSess, reason := s.resolveAdminSessionWithReason(r)
		if reason != nil {
			writeError(w, reason.status, reason.code, reason.msg)
			return
		}
		if adminSess != nil {
			if r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodDelete {
				if !s.checkSameOriginMutation(r) {
					writeError(w, http.StatusForbidden, "CSRF_ORIGIN", "跨站请求被拒绝")
					return
				}
				if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(adminSess.CSRFToken)) != 1 {
					writeError(w, http.StatusForbidden, "CSRF_TOKEN", "安全令牌校验失败，请刷新页面重试")
					return
				}
			}
			spaceID := strings.TrimSpace(r.Header.Get("X-ShareFun-Space-ID"))
			if spaceID == "" && r.Method == http.MethodPost {
				writeError(w, http.StatusBadRequest, "MISSING_SPACE_ID", "请指定目标传输空间")
				return
			}
			auth = storage.UploadAuth{
				ActorType:         "user",
				UserID:            adminSess.AdminID,
				UserRole:          adminSess.Role,
				SpaceID:           spaceID,
				UploaderSessionID: "user:" + adminSess.AdminID,
				UploaderName:      adminSess.Username,
			}
		}
	}

	if !auth.IsUser() {
		// Guest master switch check (authenticated owner/members bypass only when acting on their own workspace; maintenance blocks guests)
		st := s.GetSettings()
		if st.MasterMode == "maintenance" {
			writeError(w, http.StatusServiceUnavailable, "MAINTENANCE", "服务暂时维护中，请稍后再试")
			return
		}
		if st.MasterMode == "pause_uploads" {
			writeError(w, http.StatusServiceUnavailable, "UPLOADS_PAUSED", "主人临时暂停了新文件接收，请稍后再试")
			return
		}

		gc, err := s.resolveGuestCapability(r, resolveOpts{
			PreferredRoles: []string{"upload", "both"},
		})
		if err != nil {
			writeError(w, err.status, err.code, err.msg)
			return
		}
		if gc.Role != "upload" && gc.Role != "both" {
			writeError(w, http.StatusForbidden, "FORBIDDEN_ROLE", "此链接仅支持下载，不允许上传")
			return
		}
		if gc.TokenPaused {
			writeError(w, http.StatusLocked, "TOKEN_PAUSED", "主人已暂停此上传链接")
			return
		}
		auth = storage.UploadAuth{
			ActorType:         "guest",
			SpaceID:           gc.SpaceID,
			TokenID:           gc.TokenID,
			UploaderSessionID: gc.SessionID,
		}
	}

	// Bound active concurrent upload streams gracefully
	if r.Method == http.MethodPost || r.Method == http.MethodPatch {
		if !s.uploadSem.TryAcquire() {
			w.Header().Set("Retry-After", "3")
			writeError(w, http.StatusServiceUnavailable, "SERVER_BUSY", "当前上传通道已满，请几秒后自动重试")
			return
		}
		defer s.uploadSem.Release()
	}

	ctx := context.WithValue(r.Context(), storage.CtxUploadAuthKey, auth)
	ctx = context.WithValue(ctx, storage.CtxClientIPKey, ratelimit.ExtractClientIP(r, s.Cfg))
	if chunkSHA := strings.TrimSpace(r.Header.Get("X-Chunk-SHA256")); chunkSHA != "" {
		ctx = context.WithValue(ctx, storage.CtxChunkSHA256Key, chunkSHA)
	}
	r = r.WithContext(ctx)

	http.StripPrefix("/api/v1/tus", s.TusHandler.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.Trim(r.URL.Path, "/")

		switch r.Method {
		case http.MethodPost:
			if trimmed != "" {
				writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
				return
			}
			s.TusHandler.PostFile(w, r)
		case http.MethodHead:
			if trimmed == "" {
				writeError(w, http.StatusNotFound, "NOT_FOUND", "not found")
				return
			}
			s.TusHandler.HeadFile(w, r)
		case http.MethodPatch:
			if trimmed == "" {
				writeError(w, http.StatusNotFound, "NOT_FOUND", "not found")
				return
			}
			s.TusHandler.PatchFile(w, r)
		case http.MethodDelete:
			if trimmed == "" {
				writeError(w, http.StatusNotFound, "NOT_FOUND", "not found")
				return
			}
			s.TusHandler.DelFile(w, r)
		default:
			writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		}
	}))).ServeHTTP(w, r)
}
