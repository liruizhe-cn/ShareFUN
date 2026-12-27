package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sharefun/internal/crypto"
	"sharefun/internal/sanitize"
)

type SpaceLinkDTO struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	Prefix    string `json:"prefix"`
	Token     string `json:"token"`
	Path      string `json:"path"`
	URL       string `json:"url"`
	Revoked   bool   `json:"revoked"`
	Paused    bool   `json:"paused"`
	RevokedAt *int64 `json:"revoked_at,omitempty"`
	PausedAt  *int64 `json:"paused_at,omitempty"`
}

type SpaceDTO struct {
	ID            string `json:"id"`
	Mode          string `json:"mode"`
	Bidirectional bool   `json:"bidirectional"`
	ReceivePolicy string `json:"receive_policy"`
	Title         string `json:"title"`
	Note          string `json:"note"`
	HasPasscode   bool   `json:"has_passcode"`
	MaxTotalBytes int64  `json:"max_total_bytes"`
	MaxFileBytes  int64  `json:"max_file_bytes"`
	MaxFiles      int64  `json:"max_files"`
	MaxDownloads  int64  `json:"max_downloads"`
	UsedBytes     int64  `json:"used_bytes"`
	ReservedBytes int64  `json:"reserved_bytes"`
	FileCount     int64  `json:"file_count"`
	// file_count is a reservation counter. Only ready_count describes committed files.
	ReadyCount         int64          `json:"ready_count"`
	UploadingCount     int64          `json:"uploading_count"`
	VerifyingCount     int64          `json:"verifying_count"`
	DownloadableCount  int64          `json:"downloadable_count"` // before checking the link itself, for a new guest
	DownloadCount      int64          `json:"download_count"`     // includes previews, deduplicated per guest/file lease
	OneTimeConsumed    bool           `json:"one_time_consumed"`
	ClaimedBySessionID string         `json:"claimed_by_session_id,omitempty"`
	BatchClosedAt      *int64         `json:"batch_closed_at,omitempty"`
	Status             string         `json:"status"`
	IntakeState        string         `json:"intake_state"`
	RetentionPolicy    string         `json:"retention_policy"`
	PurgeAt            *int64         `json:"purge_at,omitempty"`
	TrashedAt          *int64         `json:"trashed_at,omitempty"`
	ExpiresAt          *int64         `json:"expires_at"`
	CreatedAt          int64          `json:"created_at"`
	UpdatedAt          int64          `json:"updated_at"`
	ActiveLinkCount    int            `json:"active_link_count"`
	Links              []SpaceLinkDTO `json:"links"`
	Files              []FileDTO      `json:"files,omitempty"`
}

type FileDTO struct {
	FileID            string `json:"file_id"`
	SpaceID           string `json:"space_id"`
	SpaceMode         string `json:"space_mode,omitempty"`
	SpaceTitle        string `json:"space_title,omitempty"`
	Name              string `json:"name"`
	RelPath           string `json:"rel_path"`
	MimeType          string `json:"mime_type"`
	DeclaredSize      int64  `json:"declared_size"`
	Size              int64  `json:"size"`
	UploadedBytes     int64  `json:"uploaded_bytes"`
	State             string `json:"state"`
	SHA256            string `json:"sha256,omitempty"`
	UploaderName      string `json:"uploader_name"`
	UploaderNote      string `json:"uploader_note"`
	DownloadCount     int64  `json:"download_count"`
	DownloadExhausted bool   `json:"download_exhausted,omitempty"`
	CreatedAt         int64  `json:"created_at"`
	CommittedAt       *int64 `json:"committed_at"`
	TrashedAt         *int64 `json:"trashed_at,omitempty"`
}

func parseCursor(raw string) (createdAt int64, id string, ok bool) {
	if raw == "" {
		return 0, "", false
	}
	parts := strings.SplitN(raw, ":", 2)
	if len(parts) != 2 || parts[1] == "" {
		return 0, "", false
	}
	ts, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, "", false
	}
	return ts, parts[1], true
}

func parseLimit(raw string, defVal, maxVal int) int {
	if raw == "" {
		return defVal
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defVal
	}
	if n > maxVal {
		return maxVal
	}
	return n
}

func (s *Server) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	now := time.Now().Unix()

	usage, err := s.Store.GetUserUsage(r.Context(), sess.AdminID, sess.QuotaBytes)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取空间用量")
		return
	}

	var expiringSoon, trashedSpaces int64
	_ = s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM spaces WHERE owner_id = ? AND status = 'active' AND trashed_at IS NULL AND expires_at > ? AND expires_at <= ?`, sess.AdminID, now, now+24*3600).Scan(&expiringSoon)
	_ = s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM spaces WHERE owner_id = ? AND trashed_at IS NOT NULL`, sess.AdminID).Scan(&trashedSpaces)

	resp := map[string]any{
		"role":             sess.Role,
		"quota_bytes":      sess.QuotaBytes,
		"usage":            usage,
		"storage_by_mode":  usage.StorageByMode,
		"active_spaces":    usage.ActiveSpaceCount,
		"total_files":      usage.FileCount,
		"expiring_soon":    expiringSoon,
		"trashed_spaces":   trashedSpaces,
		"trashed_files":    usage.TrashedFileCount,
		"active_transfers": len(s.listTransfersForOwner(sess.AdminID)),
	}
	if sess.IsOwner() {
		ds, derr := s.Store.DiskStats(r.Context())
		if derr != nil {
			writeError(w, http.StatusInternalServerError, "DISK_ERR", "无法读取磁盘状态")
			return
		}
		resp["disk"] = ds
		resp["settings"] = s.GetSettings()
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAdminCreateSpace(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	var req struct {
		Mode            string `json:"mode"` // send | receive | relay
		Bidirectional   bool   `json:"bidirectional"`
		ReceivePolicy   string `json:"receive_policy"`   // multi | one_time | permanent
		RetentionPolicy string `json:"retention_policy"` // retain (default) | auto_purge
		PurgeAfterSec   *int64 `json:"purge_after_seconds"`
		Title           string `json:"title"`
		Note            string `json:"note"`
		Passcode        string `json:"passcode"`
		ExpiresInSec    *int64 `json:"expires_in_seconds"` // nil = default, 0 = never
		MaxTotalBytes   *int64 `json:"max_total_bytes"`
		MaxFileBytes    *int64 `json:"max_file_bytes"`
		MaxFiles        *int64 `json:"max_files"`
		MaxDownloads    *int64 `json:"max_downloads"`
	}
	if err := decodeJSON(r, &req, 64*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	if req.Mode != "send" && req.Mode != "receive" && req.Mode != "relay" {
		writeError(w, http.StatusBadRequest, "INVALID_MODE", "无效的传输模式")
		return
	}
	if req.ReceivePolicy == "" {
		req.ReceivePolicy = "multi"
	}
	if req.ReceivePolicy != "multi" && req.ReceivePolicy != "one_time" && req.ReceivePolicy != "permanent" {
		writeError(w, http.StatusBadRequest, "INVALID_POLICY", "无效的收件策略")
		return
	}
	// Enforce per-user capabilities strictly on server side
	switch req.Mode {
	case "send":
		if !sess.Capabilities.CanSend {
			writeError(w, http.StatusForbidden, "CAPABILITY_DISABLED", "当前账号未开启发送权限")
			return
		}
	case "receive":
		if !sess.Capabilities.CanReceive {
			writeError(w, http.StatusForbidden, "CAPABILITY_DISABLED", "当前账号未开启收件权限")
			return
		}
		if req.ReceivePolicy == "permanent" && !sess.Capabilities.CanPermanentReceive {
			writeError(w, http.StatusForbidden, "CAPABILITY_DISABLED", "当前账号未开启长期收件入口权限")
			return
		}
	case "relay":
		if !sess.Capabilities.CanRelay {
			writeError(w, http.StatusForbidden, "CAPABILITY_DISABLED", "当前账号未开启中转权限")
			return
		}
	}
	if req.Mode != "relay" {
		req.Bidirectional = false
	}
	if req.RetentionPolicy == "" {
		req.RetentionPolicy = "retain"
	}
	if req.RetentionPolicy != "retain" && req.RetentionPolicy != "auto_purge" {
		writeError(w, http.StatusBadRequest, "INVALID_RETENTION", "无效的保留策略")
		return
	}

	var passcodeHash sql.NullString
	if pc := strings.TrimSpace(req.Passcode); pc != "" {
		h, err := crypto.HashPassword(r.Context(), pc)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "AUTH_BUSY", "系统繁忙，请重试")
			return
		}
		passcodeHash = sql.NullString{String: h, Valid: true}
	}

	st := s.GetSettings()
	now := time.Now().Unix()
	var expiresAt sql.NullInt64
	if req.Mode == "receive" && req.ReceivePolicy == "permanent" {
		expiresAt = sql.NullInt64{Valid: false}
	} else if req.ExpiresInSec != nil {
		if sess.MaxExpirySec > 0 && (*req.ExpiresInSec <= 0 || *req.ExpiresInSec > sess.MaxExpirySec) {
			writeError(w, http.StatusBadRequest, "EXPIRY_EXCEEDS_LIMIT", "链接有效期超出账号允许上限")
			return
		}
		if *req.ExpiresInSec > 0 {
			expiresAt = sql.NullInt64{Int64: now + *req.ExpiresInSec, Valid: true}
		}
	} else {
		effExp := st.DefaultExpirySeconds
		if sess.MaxExpirySec > 0 && (effExp <= 0 || effExp > sess.MaxExpirySec) {
			effExp = sess.MaxExpirySec
		}
		if effExp > 0 {
			expiresAt = sql.NullInt64{Int64: now + effExp, Valid: true}
		}
	}

	var purgeAt sql.NullInt64
	if req.RetentionPolicy == "auto_purge" {
		if req.PurgeAfterSec != nil && *req.PurgeAfterSec > 0 {
			purgeAt = sql.NullInt64{Int64: now + *req.PurgeAfterSec, Valid: true}
		} else if expiresAt.Valid {
			purgeAt = sql.NullInt64{Int64: expiresAt.Int64 + s.Store.BlobPurgeGraceSeconds(), Valid: true}
		}
	}

	maxTotal := int64(-1)
	if req.MaxTotalBytes != nil {
		maxTotal = *req.MaxTotalBytes
	}
	maxFile := int64(-1)
	if req.MaxFileBytes != nil {
		maxFile = *req.MaxFileBytes
	}
	maxFiles := int64(-1)
	if req.MaxFiles != nil {
		maxFiles = *req.MaxFiles
	}
	maxDownloads := int64(-1)
	if req.MaxDownloads != nil {
		maxDownloads = *req.MaxDownloads
	}

	spaceID := crypto.NewID()
	bidirInt := 0
	if req.Bidirectional {
		bidirInt = 1
	}

	type tokSpec struct {
		role, prefix string
	}
	var specs []tokSpec
	switch req.Mode {
	case "send":
		specs = []tokSpec{{role: "download", prefix: crypto.PrefixSendDownload}}
	case "receive":
		specs = []tokSpec{{role: "upload", prefix: crypto.PrefixReceiveUpload}}
	case "relay":
		if req.Bidirectional {
			specs = []tokSpec{{role: "both", prefix: crypto.PrefixRelayRoom}}
		} else {
			specs = []tokSpec{
				{role: "upload", prefix: crypto.PrefixRelayUpload},
				{role: "download", prefix: crypto.PrefixRelayDownload},
			}
		}
	}

	type preparedTok struct {
		id, role, prefix, raw, hash, ct string
	}
	var toks []preparedTok
	for _, sp := range specs {
		raw, hashHex, err := crypto.NewCapabilityToken(sp.prefix)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "生成授权令牌失败")
			return
		}
		ct, err := s.KeyBox.EncryptString(raw)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "加密授权令牌失败")
			return
		}
		toks = append(toks, preparedTok{
			id:     crypto.NewID(),
			role:   sp.role,
			prefix: sp.prefix,
			raw:    raw,
			hash:   hashHex,
			ct:     ct,
		})
	}

	cleanTitle := sanitize.CleanUTF8Field(req.Title, 120, false)
	cleanNote := sanitize.CleanUTF8Field(req.Note, 500, true)

	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO spaces (id, owner_id, mode, bidirectional, receive_policy, retention_policy, purge_at, title, note, passcode_hash, max_total_bytes, max_file_bytes, max_files, max_downloads, status, intake_state, expires_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', 'open', ?, ?, ?)`,
			spaceID, sess.AdminID, req.Mode, bidirInt, req.ReceivePolicy, req.RetentionPolicy, purgeAt, cleanTitle, cleanNote,
			passcodeHash, maxTotal, maxFile, maxFiles, maxDownloads, expiresAt, now, now); err != nil {
			return err
		}
		for _, t := range toks {
			if _, err := tx.ExecContext(r.Context(), `
				INSERT INTO space_tokens (id, space_id, token_hash, token_ciphertext, prefix, role, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				t.id, spaceID, t.hash, t.ct, t.prefix, t.role, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "创建传输空间失败")
		return
	}

	s.auditAction(r.Context(), "SPACE_CREATE", sess.AdminID, sess.Username, "space", spaceID, spaceID, "ok", "mode="+req.Mode)
	dto, err := s.loadSpaceDTOForOwner(r.Context(), r, sess.AdminID, spaceID, true, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "加载空间失败")
		return
	}
	writeJSON(w, http.StatusCreated, dto)
}

func (s *Server) handleAdminListSpaces(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	modeFilter := strings.TrimSpace(r.URL.Query().Get("mode"))
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	expiringOnly := r.URL.Query().Get("expiring") == "1"
	trashedOnly := r.URL.Query().Get("trashed") == "1"
	includeLinks := r.URL.Query().Get("include_links") != "0"
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := parseLimit(r.URL.Query().Get("limit"), 50, 200)
	curTS, curID, hasCursor := parseCursor(r.URL.Query().Get("cursor"))

	query := `SELECT id, created_at FROM spaces WHERE owner_id = ?`
	args := []any{sess.AdminID}
	if trashedOnly {
		query += ` AND trashed_at IS NOT NULL`
	} else {
		query += ` AND trashed_at IS NULL`
	}
	if modeFilter != "" && modeFilter != "all" {
		query += ` AND mode = ?`
		args = append(args, modeFilter)
	}
	if r.URL.Query().Get("fixed_inbox") == "1" {
		// A paused permanent dropbox remains manageable here. Revoked links
		// and boxes converted to a time-limited share are no longer reusable.
		query += ` AND mode = 'receive' AND receive_policy = 'permanent'
			AND expires_at IS NULL AND status IN ('active','paused') AND trashed_at IS NULL
			AND EXISTS (SELECT 1 FROM space_tokens t WHERE t.space_id = spaces.id
				AND t.role = 'upload' AND t.revoked_at IS NULL)`
	}
	// Effective expiry is immediate, even before the background sweep runs.
	now := time.Now().Unix()
	switch statusFilter {
	case "", "all":
	case "expired":
		query += ` AND (status = 'expired' OR (status IN ('active','paused') AND expires_at <= ?))`
		args = append(args, now)
	case "active", "paused":
		query += ` AND status = ? AND (expires_at IS NULL OR expires_at > ?)`
		args = append(args, statusFilter, now)
	default:
		query += ` AND status = ?`
		args = append(args, statusFilter)
	}
	if expiringOnly {
		query += ` AND status = 'active' AND expires_at > ? AND expires_at <= ?`
		args = append(args, now, now+24*3600)
	}
	if q != "" {
		like := "%" + q + "%"
		query += ` AND (title LIKE ? OR note LIKE ? OR id IN (SELECT space_id FROM files WHERE original_name LIKE ? AND deleted_at IS NULL AND trashed_at IS NULL))`
		args = append(args, like, like, like)
	}
	if hasCursor {
		query += ` AND (created_at < ? OR (created_at = ? AND id < ?))`
		args = append(args, curTS, curTS, curID)
	}
	query += ` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.Read.QueryContext(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "查询失败")
		return
	}
	type idRow struct {
		id        string
		createdAt int64
	}
	var items []idRow
	for rows.Next() {
		var r idRow
		if err := rows.Scan(&r.id, &r.createdAt); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取传输列表")
			return
		}
		items = append(items, r)
	}
	rows.Close()
	if rows.Err() != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "传输列表读取中断，请重试")
		return
	}

	hasMore := false
	if len(items) > limit {
		hasMore = true
		items = items[:limit]
	}

	list := make([]SpaceDTO, 0, len(items))
	for _, it := range items {
		dto, err := s.loadSpaceDTOForOwner(r.Context(), r, sess.AdminID, it.id, false, includeLinks)
		if isSQLiteErrNotFound(err) {
			continue
		} // concurrently purged
		if err != nil {
			writeError(w, http.StatusInternalServerError, "DB_ERR", "无法更新传输信息，请稍后重试")
			return
		}
		list = append(list, *dto)
	}
	var nextCursor string
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		nextCursor = fmt.Sprintf("%d:%s", last.createdAt, last.id)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"spaces":      list,
		"next_cursor": nextCursor,
		"has_more":    hasMore,
	})
}

func (s *Server) handleAdminGetSpace(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	dto, err := s.loadSpaceDTOForOwner(r.Context(), r, sess.AdminID, spaceID, true, true)
	if err != nil && !isSQLiteErrNotFound(err) {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取传输详情，请稍后重试")
		return
	}
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该传输空间")
		return
	}
	writeJSON(w, http.StatusOK, dto)
}

func (s *Server) handleAdminGetSpaceLinks(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	var exists int
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID).Scan(&exists); err != nil || exists == 0 {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该传输空间")
		return
	}
	links, err := s.loadSpaceLinks(r.Context(), r, spaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取链接，请稍后重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": links})
}
