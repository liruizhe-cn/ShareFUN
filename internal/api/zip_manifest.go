package api

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"sharefun/internal/crypto"
)

const (
	zipManifestTTL      = 10 * time.Minute
	zipManifestMaxFiles = 5000
	zipManifestMaxItems = 2048
)

type zipManifestEntry struct {
	spaceID   string
	ownerID   string
	actorKey  string
	fileIDs   []string
	expiresAt time.Time
}

type ZipManifestStore struct {
	mu      sync.Mutex
	entries map[string]zipManifestEntry
}

func NewZipManifestStore() *ZipManifestStore {
	return &ZipManifestStore{
		entries: make(map[string]zipManifestEntry),
	}
}

func (z *ZipManifestStore) Create(spaceID, ownerID, actorKey string, fileIDs []string) (id string, exp time.Time) {
	now := time.Now()
	exp = now.Add(zipManifestTTL)
	id = "zm_" + crypto.NewID()[:20]

	z.mu.Lock()
	defer z.mu.Unlock()
	if len(z.entries) >= zipManifestMaxItems {
		for k, v := range z.entries {
			if now.After(v.expiresAt) {
				delete(z.entries, k)
			}
		}
	}
	clean := make([]string, 0, len(fileIDs))
	seen := make(map[string]struct{}, len(fileIDs))
	for _, fid := range fileIDs {
		t := strings.TrimSpace(fid)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		clean = append(clean, t)
	}
	z.entries[id] = zipManifestEntry{
		spaceID:   spaceID,
		ownerID:   ownerID,
		actorKey:  actorKey,
		fileIDs:   clean,
		expiresAt: exp,
	}
	return id, exp
}

func (z *ZipManifestStore) Get(id, spaceID, actorKey string) ([]string, bool) {
	now := time.Now()
	z.mu.Lock()
	defer z.mu.Unlock()
	e, ok := z.entries[id]
	if !ok {
		return nil, false
	}
	if now.After(e.expiresAt) {
		delete(z.entries, id)
		return nil, false
	}
	if e.spaceID != spaceID || e.actorKey != actorKey {
		return nil, false
	}
	out := make([]string, len(e.fileIDs))
	copy(out, e.fileIDs)
	return out, true
}

func (z *ZipManifestStore) PurgeByOwner(ownerID string) {
	if ownerID == "" {
		return
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	for k, v := range z.entries {
		if v.ownerID == ownerID {
			delete(z.entries, k)
		}
	}
}

func (s *Server) handleGuestCreateZipManifest(w http.ResponseWriter, r *http.Request) {
	st := s.GetSettings()
	if st.MasterMode == "maintenance" {
		writeError(w, http.StatusServiceUnavailable, "MAINTENANCE", "服务暂时维护中")
		return
	}
	spaceID := r.PathValue("spaceID")
	gc, err := s.resolveGuestCapability(r, resolveOpts{
		ExpectedSpaceID: spaceID,
		PreferredRoles:  []string{"download", "both"},
	})
	if err != nil {
		writeError(w, err.status, err.code, err.msg)
		return
	}
	if gc.Role != "download" && gc.Role != "both" {
		writeError(w, http.StatusForbidden, "FORBIDDEN_ROLE", "上传链接无权打包下载文件")
		return
	}
	if gc.TokenPaused || gc.SpaceStatus == "paused" {
		writeError(w, http.StatusLocked, "TOKEN_PAUSED", "此下载链接已暂停")
		return
	}
	s.createZipManifestCommon(w, r, spaceID, gc.OwnerID, gc.SessionID, false)
}

func (s *Server) handleAdminCreateZipManifest(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	var exists int
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID).Scan(&exists); err != nil || exists == 0 {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该传输空间")
		return
	}
	s.createZipManifestCommon(w, r, spaceID, sess.AdminID, "user:"+sess.AdminID, true)
}

func (s *Server) createZipManifestCommon(w http.ResponseWriter, r *http.Request, spaceID, ownerID, actorKey string, isWorkspaceOwner bool) {
	var req struct {
		FileIDs []string `json:"file_ids"`
	}
	if err := decodeJSON(r, &req, 2*1024*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	if len(req.FileIDs) == 0 {
		writeError(w, http.StatusBadRequest, "EMPTY_SELECTION", "请至少选择一个文件")
		return
	}
	if len(req.FileIDs) > zipManifestMaxFiles {
		writeError(w, http.StatusBadRequest, "TOO_MANY_FILES", "单次打包最多支持 5000 个文件")
		return
	}

	// Strict all-or-nothing file ownership & space-scope validation (blocks mixed-tenant manifest hijack!)
	validSet := make(map[string]int64)
	var limit int64
	var query string
	var qArgs []any
	if isWorkspaceOwner {
		query = `SELECT f.file_id, f.download_count FROM files f JOIN spaces s ON s.id = f.space_id JOIN blobs b ON b.blob_id = f.blob_id WHERE f.space_id = ? AND s.owner_id = ? AND f.state = 'ready' AND b.state = 'ready' AND f.deleted_at IS NULL AND f.trashed_at IS NULL`
		qArgs = []any{spaceID, ownerID}
	} else {
		if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT max_downloads FROM spaces WHERE id = ?`, spaceID).Scan(&limit); err != nil {
			writeError(w, http.StatusInternalServerError, "DB_ERR", "读取下载限制失败")
			return
		}
		query = `SELECT file_id, download_count FROM v_downloadable_files WHERE space_id = ?`
		qArgs = []any{spaceID}
	}
	rows, err := s.DB.Read.QueryContext(r.Context(), query, qArgs...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "校验文件清单失败")
		return
	}
	for rows.Next() {
		var fid string
		var downloads int64
		if err = rows.Scan(&fid, &downloads); err != nil {
			break
		}
		validSet[fid] = downloads
	}
	rows.Close()
	if err != nil || rows.Err() != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "读取文件清单失败")
		return
	}

	cleanIDs := make([]string, 0, len(req.FileIDs))
	seen := make(map[string]struct{}, len(req.FileIDs))
	for _, raw := range req.FileIDs {
		fid := strings.TrimSpace(raw)
		if fid == "" {
			continue
		}
		if _, ok := validSet[fid]; !ok {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "所选文件不存在或不属于当前空间")
			return
		}
		if _, dup := seen[fid]; dup {
			continue
		}
		if limit > 0 && validSet[fid] >= limit && !s.hasActiveLease(r.Context(), s.computeLeaseKey(r, spaceID, fid, actorKey)) {
			writeError(w, http.StatusGone, "MAX_DOWNLOADS_REACHED", "部分文件已达到下载上限，请重新选择文件")
			return
		}
		seen[fid] = struct{}{}
		cleanIDs = append(cleanIDs, fid)
	}
	if len(cleanIDs) == 0 {
		writeError(w, http.StatusBadRequest, "EMPTY_SELECTION", "请至少选择一个有效文件")
		return
	}

	id, exp := s.zipManifests.Create(spaceID, ownerID, actorKey, cleanIDs)
	writeJSON(w, http.StatusCreated, map[string]any{
		"manifest_id": id,
		"expires_at":  exp.Unix(),
		"count":       len(cleanIDs),
	})
}
