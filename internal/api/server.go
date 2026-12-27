package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tus/tusd/v2/pkg/handler"
	"github.com/tus/tusd/v2/pkg/memorylocker"

	"sharefun/internal/config"
	"sharefun/internal/crypto"
	"sharefun/internal/db"
	"sharefun/internal/ratelimit"
	"sharefun/internal/sse"
	"sharefun/internal/storage"
	"sharefun/internal/webui"
)

const (
	adminCookieName = "sf_admin_session"
)

type RuntimeSettings struct {
	MaxStorageBytes         int64  `json:"max_storage_bytes"`
	MaxFileSizeBytes        int64  `json:"max_file_size_bytes"`
	DefaultExpirySeconds    int64  `json:"default_expiry_seconds"`
	MaxConcurrentUploads    int    `json:"max_concurrent_uploads"`
	MaxConcurrentDownloads  int    `json:"max_concurrent_downloads"`
	MaxConcurrentZips       int    `json:"max_concurrent_zips"`
	UploadRateLimitBPS      int64  `json:"upload_rate_limit_bps"`
	DownloadRateLimitBPS    int64  `json:"download_rate_limit_bps"`
	MasterMode              string `json:"master_mode"` // "normal" | "pause_uploads" | "maintenance"
	BrandName               string `json:"brand_name"`
	BrandSubtitle           string `json:"brand_subtitle"`
	DefaultTheme            string `json:"default_theme"` // "system" | "light" | "dark"
	AutoCleanupGraceSeconds int64  `json:"auto_cleanup_grace_seconds"`
	MinFreeDiskBytes        int64  `json:"min_free_disk_bytes"`
}

type LiveTransfer struct {
	ID          string `json:"id"`
	OwnerID     string `json:"-"`
	Direction   string `json:"direction"` // "upload" | "download"
	SpaceID     string `json:"space_id"`
	SpaceMode   string `json:"space_mode"`
	FileID      string `json:"file_id"`
	Filename    string `json:"filename"`
	TotalBytes  int64  `json:"total_bytes"`
	DoneBytes   int64  `json:"done_bytes"`
	SpeedBPS    int64  `json:"speed_bps"`
	StartedAt   int64  `json:"started_at"`
	UpdatedAt   int64  `json:"updated_at"`
	ClientLabel string `json:"client_label"`
	cancelFn    func()
}

type Server struct {
	Cfg       *config.Config
	DB        *db.DB
	Store     *storage.Manager
	KeyBox    *crypto.KeyBox
	Hub       *sse.Hub
	Bandwidth *ratelimit.BandwidthManager
	Logger    *slog.Logger
	Version   string
	StartedAt time.Time

	TusStore     *storage.ShareFunStore
	TusHandler   *handler.UnroutedHandler
	zipManifests *ZipManifestStore

	authLimiter      *ratelimit.LimiterMap
	apiLimiter       *ratelimit.LimiterMap
	loginFailures    *ratelimit.FailureTracker
	passcodeFailures *ratelimit.FailureTracker
	uploadSem        *ratelimit.Semaphore
	downloadSem      *ratelimit.Semaphore
	zipSem           *ratelimit.Semaphore

	settingsMu sync.RWMutex
	settings   RuntimeSettings

	transfersMu sync.RWMutex
	transfers   map[string]*LiveTransfer

	setupMu        sync.Mutex
	bootstrapToken string
	setupDone      atomic.Bool

	mux *http.ServeMux
}

func NewServer(cfg *config.Config, database *db.DB, store *storage.Manager, keyBox *crypto.KeyBox, logger *slog.Logger, version string) (*Server, error) {
	s := &Server{
		Cfg:              cfg,
		DB:               database,
		Store:            store,
		KeyBox:           keyBox,
		Hub:              sse.NewHub(),
		Bandwidth:        ratelimit.NewBandwidthManager(cfg),
		Logger:           logger,
		Version:          version,
		StartedAt:        time.Now(),
		zipManifests:     NewZipManifestStore(),
		authLimiter:      ratelimit.NewLimiterMap(0.5, 10),
		apiLimiter:       ratelimit.NewLimiterMap(float64(maxInt(cfg.RateLimitBurst, 20)), maxInt(cfg.RateLimitBurst, 20)),
		loginFailures:    ratelimit.NewFailureTracker(),
		passcodeFailures: ratelimit.NewFailureTracker(),
		uploadSem:        ratelimit.NewSemaphore(cfg.MaxConcurrentUploads),
		downloadSem:      ratelimit.NewSemaphore(cfg.MaxConcurrentDownload),
		zipSem:           ratelimit.NewSemaphore(cfg.MaxConcurrentZips),
		transfers:        make(map[string]*LiveTransfer),
		mux:              http.NewServeMux(),
	}

	s.Store.OnUserExpired = func(userID string) {
		s.enforceUserExpired(context.Background(), userID)
	}
	s.loadSettings(context.Background())
	if err := s.initBootstrapState(context.Background()); err != nil {
		return nil, err
	}
	if err := s.initTus(); err != nil {
		return nil, err
	}
	s.registerRoutes()
	return s, nil
}

func (s *Server) initBootstrapState(ctx context.Context) error {
	var count int
	if err := s.DB.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM admins`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		s.setupDone.Store(true)
		_ = os.Remove(filepath.Join(s.Store.MetaDir, ".setup-token"))
		return nil
	}
	tok := s.Cfg.BootstrapToken
	if tok == "" {
		var err error
		tok, err = crypto.RandomBase64URL(16)
		if err != nil {
			return err
		}
	}
	s.bootstrapToken = tok
	tokPath := filepath.Join(s.Store.MetaDir, ".setup-token")
	if err := os.Remove(tokPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(tokPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(tok + "\n")
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	// ShareFUN 1.0 security hardening: NEVER print plaintext setup_token to stdout/docker logs!
	s.Logger.Warn("FIRST-BOOT ADMIN SETUP REQUIRED",
		"setup_url", "/setup",
		"token_file", tokPath,
		"hint", "read setup token from token_file on host (chmod 0600)",
	)
	return nil
}

func (s *Server) initTus() error {
	s.TusStore = &storage.ShareFunStore{
		Mgr:       s.Store,
		Bandwidth: s.Bandwidth,
		OnStart: func(ownerID, spaceID, fileID, uploadID, name, relPath string, size int64) {
			now := time.Now().Unix()
			s.trackTransfer(&LiveTransfer{
				ID:         uploadID,
				OwnerID:    ownerID,
				Direction:  "upload",
				SpaceID:    spaceID,
				FileID:     fileID,
				Filename:   name,
				TotalBytes: size,
				DoneBytes:  0,
				StartedAt:  now,
				UpdatedAt:  now,
			})
			s.Hub.PublishSpace(ownerID, spaceID, sse.Event{
				Type: "file_started",
				Data: map[string]any{
					"file_id":   fileID,
					"upload_id": uploadID,
					"name":      name,
					"rel_path":  relPath,
					"size":      size,
					"state":     "uploading",
				},
			})
		},
		OnCommit: func(n storage.CommitNotification) {
			s.untrackTransfer(n.UploadID)
			s.Hub.PublishSpace(n.OwnerID, n.SpaceID, sse.Event{
				Type: "file_ready",
				Data: n,
			})
		},
		OnAbort: func(uploadID string) {
			s.untrackTransfer(uploadID)
		},
	}

	composer := handler.NewStoreComposer()
	s.TusStore.UseIn(composer)
	memorylocker.New().UseIn(composer)

	h, err := handler.NewUnroutedHandler(handler.Config{
		BasePath:                "/api/v1/tus/",
		StoreComposer:           composer,
		RespectForwardedHeaders: true,
		DisableDownload:         true,
		DisableConcatenation:    true,
		NotifyUploadProgress:    true,
		UploadProgressInterval:  500 * time.Millisecond,
		NetworkTimeout:          45 * time.Second,
	})
	if err != nil {
		return err
	}
	s.TusHandler = h

	// Consume tusd progress channel -> coalesced per-owner SSE + live transfers map (zero DB writes)
	go func() {
		for evt := range h.UploadProgress {
			spaceID := evt.Upload.Storage["space_id"]
			fileID := evt.Upload.Storage["file_id"]
			ownerID := evt.Upload.Storage["owner_id"]
			if spaceID == "" {
				continue
			}
			s.updateTransferProgress(evt.Upload.ID, evt.Upload.Offset)
			s.Hub.PublishSpace(ownerID, spaceID, sse.Event{
				Type: "file_progress",
				Data: map[string]any{
					"file_id":        fileID,
					"upload_id":      evt.Upload.ID,
					"uploaded_bytes": evt.Upload.Offset,
					"total_bytes":    evt.Upload.Size,
				},
			})
		}
	}()

	return nil
}

func (s *Server) loadSettings(ctx context.Context) {
	def := RuntimeSettings{
		MaxStorageBytes:         s.Cfg.MaxStorageBytes,
		MaxFileSizeBytes:        s.Cfg.MaxFileSizeBytes,
		DefaultExpirySeconds:    int64(s.Cfg.DefaultExpiry.Seconds()),
		MaxConcurrentUploads:    s.Cfg.MaxConcurrentUploads,
		MaxConcurrentDownloads:  s.Cfg.MaxConcurrentDownload,
		MaxConcurrentZips:       s.Cfg.MaxConcurrentZips,
		UploadRateLimitBPS:      s.Cfg.GlobalUploadBPS,
		DownloadRateLimitBPS:    s.Cfg.GlobalDownloadBPS,
		MasterMode:              "normal",
		BrandName:               "ShareFUN",
		BrandSubtitle:           "by Calvin",
		DefaultTheme:            "system",
		AutoCleanupGraceSeconds: int64(s.Cfg.BlobPurgeGrace.Seconds()),
		MinFreeDiskBytes:        s.Cfg.MinFreeDiskBytes,
	}

	rows, err := s.DB.Read.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err == nil {
		for rows.Next() {
			var k, v string
			if rows.Scan(&k, &v) != nil {
				continue
			}
			switch k {
			case "max_storage_bytes":
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					def.MaxStorageBytes = n
				}
			case "max_file_size_bytes":
				if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
					def.MaxFileSizeBytes = n
				}
			case "default_expiry_seconds":
				if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
					def.DefaultExpirySeconds = n
				}
			case "max_concurrent_uploads":
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					def.MaxConcurrentUploads = n
				}
			case "max_concurrent_downloads":
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					def.MaxConcurrentDownloads = n
				}
			case "max_concurrent_zips":
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					def.MaxConcurrentZips = n
				}
			case "upload_rate_limit_bps":
				if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
					def.UploadRateLimitBPS = n
				}
			case "download_rate_limit_bps":
				if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
					def.DownloadRateLimitBPS = n
				}
			case "master_mode":
				if v == "normal" || v == "pause_uploads" || v == "maintenance" {
					def.MasterMode = v
				}
			case "brand_name":
				if v != "" {
					def.BrandName = v
				}
			case "brand_subtitle":
				def.BrandSubtitle = v
			case "default_theme":
				if v == "system" || v == "light" || v == "dark" {
					def.DefaultTheme = v
				}
			case "auto_cleanup_grace_seconds":
				if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
					def.AutoCleanupGraceSeconds = n
				}
			case "min_free_disk_bytes":
				if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
					def.MinFreeDiskBytes = n
				}
			}
		}
		rows.Close()
	}

	s.settingsMu.Lock()
	s.settings = def
	s.settingsMu.Unlock()

	// Hot-reload ALL runtime controls immediately!
	s.Store.UpdateRuntimeLimits(def.MaxStorageBytes, def.MaxFileSizeBytes, def.MinFreeDiskBytes)
	s.Store.UpdateBlobPurgeGrace(def.AutoCleanupGraceSeconds)
	s.Bandwidth.Update(def.UploadRateLimitBPS, def.DownloadRateLimitBPS, s.Cfg.PerTransferBPS)
	s.uploadSem.Resize(def.MaxConcurrentUploads)
	s.downloadSem.Resize(def.MaxConcurrentDownloads)
	s.zipSem.Resize(def.MaxConcurrentZips)
}

func (s *Server) GetSettings() RuntimeSettings {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.settings
}

func (s *Server) trackTransfer(t *LiveTransfer) {
	s.transfersMu.Lock()
	s.transfers[t.ID] = t
	s.transfersMu.Unlock()
}

func (s *Server) updateTransferProgress(id string, doneBytes int64) {
	now := time.Now().Unix()
	s.transfersMu.Lock()
	if t, ok := s.transfers[id]; ok {
		elapsed := now - t.StartedAt
		if elapsed < 1 {
			elapsed = 1
		}
		t.DoneBytes = doneBytes
		t.SpeedBPS = doneBytes / elapsed
		t.UpdatedAt = now
	}
	s.transfersMu.Unlock()
}

func (s *Server) untrackTransfer(id string) {
	s.transfersMu.Lock()
	delete(s.transfers, id)
	s.transfersMu.Unlock()
}

func (s *Server) listTransfersForOwner(ownerID string) []*LiveTransfer {
	s.transfersMu.RLock()
	defer s.transfersMu.RUnlock()
	out := make([]*LiveTransfer, 0)
	for _, t := range s.transfers {
		if ownerID != "" && t.OwnerID != ownerID {
			continue
		}
		cp := *t
		cp.cancelFn = nil
		out = append(out, &cp)
	}
	return out
}

func (s *Server) abortTransfersForOwner(ownerID string) int {
	if ownerID == "" {
		return 0
	}
	s.transfersMu.Lock()
	var cancels []func()
	var ids []string
	for id, tr := range s.transfers {
		if tr.OwnerID == ownerID {
			if tr.cancelFn != nil {
				cancels = append(cancels, tr.cancelFn)
			}
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		delete(s.transfers, id)
	}
	s.transfersMu.Unlock()
	for _, fn := range cancels {
		fn()
	}
	return len(ids)
}

func (s *Server) registerRoutes() {
	// Health & Readiness
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /healthz", s.handleReady)
	s.mux.HandleFunc("GET /api/ready", s.handleReady)

	// Setup, Auth & Public Invite Redemption
	s.mux.HandleFunc("GET /api/v1/setup/status", s.handleSetupStatus)
	s.mux.HandleFunc("POST /api/v1/setup/init", s.handleSetupInit)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/v1/auth/2fa/verify", s.handleVerify2FA)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/v1/auth/me", s.handleAuthMe)
	s.mux.HandleFunc("GET /api/v1/me/usage", s.requireAuth(s.handleMyUsage))
	s.mux.HandleFunc("POST /api/v1/auth/password", s.requireAuth(s.handleChangePassword))
	s.mux.HandleFunc("POST /api/v1/auth/2fa/enroll", s.requireAuth(s.handleEnroll2FA))
	s.mux.HandleFunc("POST /api/v1/auth/2fa/confirm", s.requireAuth(s.handleConfirm2FA))
	s.mux.HandleFunc("POST /api/v1/auth/2fa/disable", s.requireAuth(s.handleDisable2FA))
	s.mux.HandleFunc("GET /api/v1/auth/sessions", s.requireAuth(s.handleListMySessions))
	s.mux.HandleFunc("DELETE /api/v1/auth/sessions/{id}", s.requireAuth(s.handleRevokeMySession))
	s.mux.HandleFunc("DELETE /api/v1/auth/sessions", s.requireAuth(s.handleRevokeAllMySessions))
	s.mux.HandleFunc("GET /api/v1/invite/{token}", s.handlePublicGetInvite)
	s.mux.HandleFunc("POST /api/v1/invite/{token}", s.handlePublicConsumeInvite)
	s.mux.HandleFunc("GET /api/v1/invites/{token}", s.handlePublicGetInvite)
	s.mux.HandleFunc("POST /api/v1/invites/{token}/redeem", s.handlePublicConsumeInvite)

	// Workspace APIs (strictly partitioned by owner_id = sess.AdminID)
	s.mux.HandleFunc("GET /api/v1/admin/stats", s.requireAuth(s.handleAdminStats))
	s.mux.HandleFunc("GET /api/v1/admin/activity", s.requireAuth(s.handleAdminActivity))
	s.mux.HandleFunc("GET /api/v1/admin/spaces", s.requireAuth(s.handleAdminListSpaces))
	s.mux.HandleFunc("POST /api/v1/admin/spaces", s.requireAuth(s.handleAdminCreateSpace))
	s.mux.HandleFunc("GET /api/v1/admin/spaces/{id}", s.requireAuth(s.handleAdminGetSpace))
	s.mux.HandleFunc("GET /api/v1/admin/spaces/{id}/links", s.requireAuth(s.handleAdminGetSpaceLinks))
	s.mux.HandleFunc("GET /api/v1/admin/spaces/{id}/bidirectional-preview", s.requireAuth(s.handleAdminBidirectionalPreview))
	s.mux.HandleFunc("PATCH /api/v1/admin/spaces/{id}", s.requireAuth(s.handleAdminPatchSpace))
	s.mux.HandleFunc("DELETE /api/v1/admin/spaces/{id}", s.requireAuth(s.handleAdminDeleteSpace))
	s.mux.HandleFunc("POST /api/v1/admin/spaces/{id}/restore", s.requireAuth(s.handleAdminRestoreSpace))
	s.mux.HandleFunc("POST /api/v1/admin/spaces/{id}/reopen", s.requireAuth(s.handleAdminReopenSpace))
	s.mux.HandleFunc("POST /api/v1/admin/spaces/{id}/forward", s.requireAuth(s.handleAdminForwardSpace))
	s.mux.HandleFunc("POST /api/v1/admin/spaces/{id}/tokens/{tid}/rotate", s.requireAuth(s.handleAdminRotateToken))
	s.mux.HandleFunc("PATCH /api/v1/admin/spaces/{id}/tokens/{tid}", s.requireAuth(s.handleAdminPatchToken))
	s.mux.HandleFunc("DELETE /api/v1/admin/spaces/{id}/files/{fid}", s.requireAuth(s.handleAdminDeleteFile))
	s.mux.HandleFunc("POST /api/v1/admin/spaces/{id}/files/{fid}/restore", s.requireAuth(s.handleAdminRestoreFile))
	s.mux.HandleFunc("DELETE /api/v1/admin/trash", s.requireAuth(s.handleAdminEmptyTrash))
	s.mux.HandleFunc("GET /api/v1/admin/files", s.requireAuth(s.handleAdminListFiles))
	s.mux.HandleFunc("GET /api/v1/admin/files/{fid}/download", s.requireAuth(s.handleAdminDownloadFile))
	s.mux.HandleFunc("GET /api/v1/admin/files/{fid}/preview", s.requireAuth(s.handleAdminDownloadFile))
	s.mux.HandleFunc("POST /api/v1/admin/spaces/{id}/zip-manifest", s.requireAuth(s.handleAdminCreateZipManifest))
	s.mux.HandleFunc("GET /api/v1/admin/spaces/{id}/zip", s.requireAuth(s.handleAdminDownloadZip))
	s.mux.HandleFunc("GET /api/v1/admin/transfers", s.requireAuth(s.handleAdminTransfers))
	s.mux.HandleFunc("DELETE /api/v1/admin/transfers/{id}", s.requireAuth(s.handleAdminAbortTransfer))
	s.mux.HandleFunc("GET /api/v1/admin/events", s.requireAuth(s.handleAdminEvents))

	// Owner-only Member Management & Server Administration APIs
	s.mux.HandleFunc("GET /api/v1/admin/users", s.requireOwner(s.handleAdminListUsers))
	s.mux.HandleFunc("POST /api/v1/admin/users", s.requireOwner(s.handleAdminCreateUser))
	s.mux.HandleFunc("PATCH /api/v1/admin/users/{id}", s.requireOwner(s.handleAdminPatchUser))
	s.mux.HandleFunc("GET /api/v1/admin/users/{id}/impact", s.requireOwner(s.handleAdminUserImpact))
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/suspend", s.requireOwner(s.handleAdminSuspendUser))
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/activate", s.requireOwner(s.handleAdminActivateUser))
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/enable", s.requireOwner(s.handleAdminActivateUser))
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/invite", s.requireOwner(s.handleAdminReissueInvite))
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/reset-login", s.requireOwner(s.handleAdminResetUserLogin))
	s.mux.HandleFunc("POST /api/v1/admin/users/{id}/revoke-sessions", s.requireOwner(s.handleAdminRevokeUserSessions))
	s.mux.HandleFunc("GET /api/v1/admin/settings", s.requireOwner(s.handleAdminGetSettings))
	s.mux.HandleFunc("PATCH /api/v1/admin/settings", s.requireOwner(s.handleAdminPatchSettings))
	s.mux.HandleFunc("POST /api/v1/admin/maintenance/cleanup", s.requireOwner(s.handleAdminCleanup))
	s.mux.HandleFunc("POST /api/v1/admin/maintenance/backup", s.requireOwner(s.handleAdminBackup))

	// Public branding info (non-sensitive)
	s.mux.HandleFunc("GET /api/v1/public/info", s.handlePublicInfo)

	// Guest Capability Exchange & Scoped Space APIs
	s.mux.HandleFunc("POST /api/v1/guest/unlock", s.handleGuestUnlock)
	s.mux.HandleFunc("GET /api/v1/g/{spaceID}/meta", s.handleGuestMeta)
	s.mux.HandleFunc("GET /api/v1/g/{spaceID}/files", s.handleGuestListFiles)
	s.mux.HandleFunc("GET /api/v1/g/{spaceID}/uploads/mine", s.handleGuestMyUploads)
	s.mux.HandleFunc("DELETE /api/v1/g/{spaceID}/uploads/{uploadID}", s.handleGuestAbortUpload)
	s.mux.HandleFunc("DELETE /api/v1/g/{spaceID}/files/{fileID}", s.handleGuestDeleteFile)
	s.mux.HandleFunc("POST /api/v1/g/{spaceID}/note", s.handleGuestUpdateNote)
	s.mux.HandleFunc("POST /api/v1/g/{spaceID}/complete", s.handleGuestCompleteBatch)
	s.mux.HandleFunc("GET /api/v1/g/{spaceID}/files/{fileID}/download", s.handleGuestDownloadFile)
	s.mux.HandleFunc("GET /api/v1/g/{spaceID}/files/{fileID}/preview", s.handleGuestDownloadFile)
	s.mux.HandleFunc("POST /api/v1/g/{spaceID}/zip-manifest", s.handleGuestCreateZipManifest)
	s.mux.HandleFunc("GET /api/v1/g/{spaceID}/zip", s.handleGuestDownloadZip)
	s.mux.HandleFunc("GET /api/v1/g/{spaceID}/events", s.handleGuestEvents)

	// Embedded tusd/v2 Upload Engine
	s.mux.HandleFunc("/api/v1/tus", s.handleTus)
	s.mux.HandleFunc("/api/v1/tus/", s.handleTus)

	// Embedded SPA Static Handler
	spaHandler := webui.Handler()
	s.mux.Handle("/", spaHandler)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' blob: data:; font-src 'self' data:; connect-src 'self'; media-src 'self' blob:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; object-src 'none'")
	}

	if strings.HasPrefix(r.URL.Path, "/api/v1/guest") || strings.HasPrefix(r.URL.Path, "/api/v1/g/") {
		ip := ratelimit.ExtractClientIP(r, s.Cfg)
		if !s.apiLimiter.Allow("api:" + ip) {
			w.Header().Set("Retry-After", "2")
			writeError(w, http.StatusTooManyRequests, "RATE_LIMITED", "请求过于频繁，请稍后重试")
			return
		}
	}

	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"version":  s.Version,
		"uptime_s": int64(time.Since(s.StartedAt).Seconds()),
	})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	var one int
	if err := s.DB.Read.QueryRowContext(r.Context(), "SELECT 1").Scan(&one); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "degraded", "reason": "db"})
		return
	}
	ds, err := s.Store.DiskStats(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "degraded", "reason": "disk"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "ready",
		"version":        s.Version,
		"uptime_s":       int64(time.Since(s.StartedAt).Seconds()),
		"low_disk_warn":  ds.LowDiskWarning,
		"hard_watermark": ds.HardWatermarkHit,
	})
}

func (s *Server) handlePublicInfo(w http.ResponseWriter, r *http.Request) {
	st := s.GetSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"brand_name":     st.BrandName,
		"brand_subtitle": st.BrandSubtitle,
		"default_theme":  st.DefaultTheme,
		"master_mode":    st.MasterMode,
		"setup_required": !s.setupDone.Load(),
		"version":        s.Version,
	})
}

func (s *Server) checkSameOriginMutation(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	if sfs != "" && sfs != "same-origin" && sfs != "none" {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil {
			return false
		}
		if !strings.EqualFold(u.Host, r.Host) {
			if s.Cfg.PublicURL != "" {
				if pu, err := url.Parse(s.Cfg.PublicURL); err == nil && strings.EqualFold(pu.Host, u.Host) {
					return true
				}
			}
			return false
		}
	}
	return true
}

func (s *Server) basePublicURL(r *http.Request) string {
	if s.Cfg.PublicURL != "" {
		return s.Cfg.PublicURL
	}
	scheme := "http"
	if ratelimit.IsRequestHTTPS(r, s.Cfg) {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s", scheme, r.Host)
}

func (s *Server) audit(ctx context.Context, eventType, actor, spaceID, detail string) {
	s.auditAction(ctx, eventType, "", actor, "", "", spaceID, "ok", detail)
}

func (s *Server) auditAction(ctx context.Context, eventType, actorID, actor, targetType, targetID, spaceID, outcome, detail string) {
	if outcome != "ok" && outcome != "denied" && outcome != "failed" {
		outcome = "ok"
	}
	_ = s.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO audit_events (id, event_type, actor, actor_id, target_type, target_id, space_id, outcome, detail, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			crypto.NewID(), eventType, actor, actorID, targetType, targetID, spaceID, outcome, crypto.RedactTokens(detail), time.Now().Unix())
		return err
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error":   code,
		"message": msg,
	})
}

func decodeJSON(r *http.Request, dst any, maxBytes int64) error {
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, maxBytes))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func isSQLiteErrNotFound(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}
