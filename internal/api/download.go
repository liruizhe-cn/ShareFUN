package api

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"sharefun/internal/crypto"
	"sharefun/internal/ratelimit"
	"sharefun/internal/sanitize"
	"sharefun/internal/sse"
	"sharefun/internal/zipstream"
)

func (s *Server) handleAdminDownloadFile(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	fileID := r.PathValue("fid")
	var spaceID string
	if err := s.DB.Read.QueryRowContext(r.Context(), `
		SELECT f.space_id
		FROM files f
		JOIN spaces s ON s.id = f.space_id
		WHERE f.file_id = ? AND s.owner_id = ? AND f.state = 'ready' AND f.deleted_at IS NULL`,
		fileID, sess.AdminID).Scan(&spaceID); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "文件不存在或尚未完成上传")
		return
	}
	s.serveSingleFile(w, r, sess.AdminID, spaceID, fileID, true, "user:"+sess.AdminID)
}

func (s *Server) handleAdminDownloadZip(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	spaceID := r.PathValue("id")
	var exists int
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM spaces WHERE id = ? AND owner_id = ?`, spaceID, sess.AdminID).Scan(&exists); err != nil || exists == 0 {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该传输空间")
		return
	}
	s.serveSpaceZip(w, r, sess.AdminID, spaceID, true, "user:"+sess.AdminID)
}

func (s *Server) handleGuestDownloadFile(w http.ResponseWriter, r *http.Request) {
	st := s.GetSettings()
	if st.MasterMode == "maintenance" {
		writeError(w, http.StatusServiceUnavailable, "MAINTENANCE", "服务暂时维护中")
		return
	}
	spaceID := r.PathValue("spaceID")
	fileID := r.PathValue("fileID")

	gc, err := s.resolveGuestCapability(r, resolveOpts{
		ExpectedSpaceID: spaceID,
		PreferredRoles:  []string{"download", "both"},
	})
	if err != nil {
		writeError(w, err.status, err.code, err.msg)
		return
	}
	if gc.Role != "download" && gc.Role != "both" {
		writeError(w, http.StatusForbidden, "FORBIDDEN_ROLE", "上传链接无权下载文件")
		return
	}
	if gc.TokenPaused || gc.SpaceStatus == "paused" {
		writeError(w, http.StatusLocked, "TOKEN_PAUSED", "此下载链接已暂停")
		return
	}
	s.serveSingleFile(w, r, gc.OwnerID, spaceID, fileID, false, gc.SessionID)
}

func (s *Server) handleGuestDownloadZip(w http.ResponseWriter, r *http.Request) {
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
		writeError(w, http.StatusForbidden, "FORBIDDEN_ROLE", "上传链接无权下载文件")
		return
	}
	if gc.TokenPaused || gc.SpaceStatus == "paused" {
		writeError(w, http.StatusLocked, "TOKEN_PAUSED", "此下载链接已暂停")
		return
	}
	s.serveSpaceZip(w, r, gc.OwnerID, spaceID, false, gc.SessionID)
}

func (s *Server) serveSingleFile(w http.ResponseWriter, r *http.Request, ownerID, spaceID, fileID string, isAdmin bool, actorKey string) {
	if !s.downloadSem.TryAcquire() {
		w.Header().Set("Retry-After", "3")
		writeError(w, http.StatusServiceUnavailable, "SERVER_BUSY", "当前下载连接已满，请稍后重试")
		return
	}
	defer s.downloadSem.Release()

	// Check if file exists at all vs not yet committed (return 409 Conflict for uncommitted in-flight files!)
	var state string
	var deletedAt, trashedAt sql.NullInt64
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT state, deleted_at, trashed_at FROM files WHERE file_id = ? AND space_id = ?`, fileID, spaceID).Scan(&state, &deletedAt, &trashedAt); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "文件不存在")
		return
	}
	if deletedAt.Valid || state == "deleted" || state == "expired" || (!isAdmin && trashedAt.Valid) {
		writeError(w, http.StatusGone, "FILE_DELETED", "文件已删除或已过期")
		return
	}
	if state != "ready" {
		writeError(w, http.StatusConflict, "FILE_NOT_READY", "文件正在传输校验中，完成后即可下载")
		return
	}

	var blobID, origName, storageKey, shaHex string
	var fileSize, dlCount, committedAt int64
	if isAdmin {
		if err := s.DB.Read.QueryRowContext(r.Context(), `
			SELECT f.blob_id, f.original_name, b.storage_key, b.sha256, f.actual_bytes, f.download_count, COALESCE(f.committed_at, f.created_at)
			FROM files f JOIN blobs b ON b.blob_id = f.blob_id
			WHERE f.file_id = ? AND f.space_id = ? AND f.state = 'ready' AND b.state = 'ready' AND f.deleted_at IS NULL`, fileID, spaceID).Scan(
			&blobID, &origName, &storageKey, &shaHex, &fileSize, &dlCount, &committedAt); err != nil {
			writeError(w, http.StatusConflict, "FILE_NOT_READY", "文件尚未就绪")
			return
		}
	} else {
		// Single visibility gate for guests: query exclusively from v_downloadable_files
		if err := s.DB.Read.QueryRowContext(r.Context(), `
			SELECT blob_id, original_name, storage_key, sha256, actual_bytes, download_count, COALESCE(committed_at, created_at)
			FROM v_downloadable_files WHERE file_id = ? AND space_id = ?`, fileID, spaceID).Scan(
			&blobID, &origName, &storageKey, &shaHex, &fileSize, &dlCount, &committedAt); err != nil {
			writeError(w, http.StatusConflict, "FILE_NOT_READY", "文件尚未就绪")
			return
		}
	}

	// Check max_downloads with 30-min lease deduplication
	leaseKey := s.computeLeaseKey(r, spaceID, fileID, actorKey)
	var maxDownloads int64 = -1
	if !isAdmin {
		if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT max_downloads FROM spaces WHERE id = ?`, spaceID).Scan(&maxDownloads); err != nil {
			writeError(w, http.StatusInternalServerError, "DB_ERR", "读取下载限制失败")
			return
		}
		if maxDownloads > 0 {
			if !s.hasActiveLease(r.Context(), leaseKey) && dlCount >= maxDownloads {
				writeError(w, http.StatusGone, "MAX_DOWNLOADS_REACHED", "此文件已达到最大下载次数上限")
				return
			}
		}
	}

	// Acquire active blob lease BEFORE opening disk file so GC can never unlink it mid-download
	s.Store.Leases.Acquire(blobID)
	defer s.Store.Leases.Release(blobID)

	diskPath := s.Store.BlobPath(storageKey)
	f, err := os.Open(diskPath)
	if err != nil {
		writeError(w, http.StatusNotFound, "BLOB_MISSING", "存储文件不可用")
		return
	}
	defer f.Close()

	// Sniff first 512 bytes for safe allowlisted MIME check
	var head [512]byte
	hn, _ := f.ReadAt(head[:], 0)
	contentType := sanitize.SafeDownloadContentType(origName, head[:hn])
	action := "DOWNLOAD"
	if strings.HasSuffix(r.Pattern, "/preview") {
		// A preview is fetched as one complete object. Do not allow a partial
		// response to be decoded using the MIME type of the original object.
		if r.Header.Get("Range") != "" {
			writeError(w, http.StatusRequestedRangeNotSatisfiable, "PREVIEW_RANGE", "预览仅支持完整文件")
			return
		}
		contentType = previewType(w, f, origName, fileSize, head[:hn])
		if contentType == "" {
			return
		}
		action = "PREVIEW"
	}

	// Mandatory XSS-proof attachment headers
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", sanitize.ContentDispositionAttachment(origName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("X-Download-Options", "noopen")
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	if shaHex != "" {
		w.Header().Set("ETag", `"sha256-`+shaHex+`"`)
	}

	dlCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	r = r.WithContext(dlCtx)
	trID := "dl-" + crypto.NewID()[:12]
	now := time.Now().Unix()
	s.trackTransfer(&LiveTransfer{
		ID:         trID,
		OwnerID:    ownerID,
		Direction:  "download",
		SpaceID:    spaceID,
		FileID:     fileID,
		Filename:   origName,
		TotalBytes: fileSize,
		StartedAt:  now,
		UpdatedAt:  now,
		cancelFn:   cancel,
	})
	defer s.untrackTransfer(trID)

	isProbe := isTinyRangeProbe(r, fileSize)
	clientIP := ratelimit.ExtractClientIP(r, s.Cfg)

	var reader io.ReadSeeker = f
	wrapped := s.Bandwidth.WrapReader(dlCtx, f, clientIP, false)
	if wrapped != f {
		reader = &throttledReadSeeker{rs: f, tr: wrapped}
	}

	cw := &countingResponseWriter{
		ResponseWriter: w,
		onBytes: func(totalWritten int64) {
			s.updateTransferProgress(trID, totalWritten)
		},
	}

	claim := downloadClaim{fileID: fileID, leaseKey: leaseKey}
	if !isAdmin && r.Method == http.MethodGet && maxDownloads > 0 {
		cw.beforeBody = func(code int) error {
			if code == http.StatusPartialContent && isProbe {
				return nil
			}
			return s.claimDownloads(r.Context(), ownerID, spaceID, []downloadClaim{claim}, action, code)
		}
	}

	http.ServeContent(cw, r, origName, time.Unix(committedAt, 0), reader)

	minGate := int64(65536)
	if fileSize < minGate {
		minGate = fileSize
	}
	if !isAdmin && maxDownloads <= 0 && r.Method == http.MethodGet && !(cw.status == http.StatusPartialContent && isProbe) && cw.status < 400 && cw.status != http.StatusNotModified && cw.written >= minGate {
		if err := s.claimDownloads(context.Background(), ownerID, spaceID, []downloadClaim{claim}, action, cw.status); err != nil {
			s.Logger.Warn("could not record guest request", "space_id", spaceID, "error", err)
		}
	}
}

func (s *Server) serveSpaceZip(w http.ResponseWriter, r *http.Request, ownerID, spaceID string, isAdmin bool, actorKey string) {
	if !s.zipSem.TryAcquire() {
		w.Header().Set("Retry-After", "3")
		writeError(w, http.StatusServiceUnavailable, "SERVER_BUSY", "打包下载队列繁忙，请稍后重试")
		return
	}
	defer s.zipSem.Release()

	// Selective file list via POST /zip-manifest (?manifest=zm_...) OR legacy ?files=id1,id2
	selected := map[string]bool{}
	if mid := strings.TrimSpace(r.URL.Query().Get("manifest")); mid != "" {
		ids, ok := s.zipManifests.Get(mid, spaceID, actorKey)
		if !ok {
			writeError(w, http.StatusGone, "MANIFEST_EXPIRED", "打包清单已过期，请重新选择文件")
			return
		}
		for _, id := range ids {
			selected[id] = true
		}
	} else if raw := strings.TrimSpace(r.URL.Query().Get("files")); raw != "" {
		for _, id := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(id); t != "" {
				selected[t] = true
			}
		}
	}

	var spaceTitle string
	var maxDownloads int64 = -1
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT title, max_downloads FROM spaces WHERE id = ?`, spaceID).Scan(&spaceTitle, &maxDownloads); err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "读取下载限制失败")
		return
	}

	var rows *sql.Rows
	var err error
	if isAdmin {
		rows, err = s.DB.Read.QueryContext(r.Context(), `
			SELECT f.file_id, f.blob_id, f.original_name, f.rel_path, b.storage_key, b.sha256, b.crc32, f.actual_bytes, f.download_count, COALESCE(f.committed_at, f.created_at)
			FROM files f
			JOIN blobs b ON b.blob_id = f.blob_id
			JOIN spaces s ON s.id = f.space_id
			WHERE f.space_id = ? AND s.owner_id = ? AND f.state = 'ready' AND b.state = 'ready' AND f.deleted_at IS NULL AND f.trashed_at IS NULL`, spaceID, ownerID)
	} else {
		rows, err = s.DB.Read.QueryContext(r.Context(), `
			SELECT file_id, blob_id, original_name, rel_path, storage_key, sha256, crc32, actual_bytes, download_count, COALESCE(committed_at, created_at)
			FROM v_downloadable_files WHERE space_id = ?`, spaceID)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "查询文件失败")
		return
	}
	var entries []zipstream.Entry
	var claims []downloadClaim
	var checkLeases []string
	var latestMod time.Time
	for rows.Next() {
		var fid, bid, name, rel, key, sha string
		var crcVal, size, dlCount, mod int64
		if err = rows.Scan(&fid, &bid, &name, &rel, &key, &sha, &crcVal, &size, &dlCount, &mod); err != nil {
			break
		}
		if len(selected) > 0 && !selected[fid] {
			continue
		}
		if !isAdmin {
			lkey := s.computeLeaseKey(r, spaceID, fid, actorKey)
			claims = append(claims, downloadClaim{fileID: fid, leaseKey: lkey})
			if maxDownloads > 0 && dlCount >= maxDownloads {
				checkLeases = append(checkLeases, lkey)
			}
		}
		mt := time.Unix(mod, 0)
		if mt.After(latestMod) {
			latestMod = mt
		}
		entries = append(entries, zipstream.Entry{
			FileID:   fid,
			BlobID:   bid,
			DiskPath: s.Store.BlobPath(key),
			RelPath:  rel,
			Name:     name,
			Size:     uint64(size),
			CRC32:    uint32(crcVal),
			SHA256:   sha,
			ModTime:  mt,
		})
	}
	rows.Close()
	if err != nil || rows.Err() != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "读取文件清单失败")
		return
	}
	if len(selected) > 0 && len(entries) != len(selected) {
		writeError(w, http.StatusConflict, "MANIFEST_CHANGED", "所选文件已发生变化，请刷新后重新选择")
		return
	}
	for _, key := range checkLeases {
		if !s.hasActiveLease(r.Context(), key) {
			writeError(w, http.StatusGone, "MAX_DOWNLOADS_REACHED", "部分文件已达到下载上限，请重新选择文件")
			return
		}
	}
	if len(entries) == 0 {
		writeError(w, http.StatusConflict, "NO_READY_FILES", "当前暂无已完成的可下载文件")
		return
	}
	if len(entries) > 5000 {
		writeError(w, http.StatusBadRequest, "TOO_MANY_FILES", "单次打包最多支持 5000 个文件")
		return
	}

	zr, err := zipstream.New(entries, s.Store.Leases)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "ZIP_ERR", "构建打包流失败")
		return
	}
	defer zr.Close()

	zipName := "ShareFUN_files.zip"
	if strings.TrimSpace(spaceTitle) != "" {
		zipName = sanitize.SanitizeFilename(spaceTitle) + ".zip"
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", sanitize.ContentDispositionAttachment(zipName))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("ETag", zr.ETag())

	dlCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	r = r.WithContext(dlCtx)
	trID := "zip-" + crypto.NewID()[:12]
	now := time.Now().Unix()
	s.trackTransfer(&LiveTransfer{
		ID:         trID,
		OwnerID:    ownerID,
		Direction:  "download",
		SpaceID:    spaceID,
		Filename:   zipName,
		TotalBytes: zr.Size(),
		StartedAt:  now,
		UpdatedAt:  now,
		cancelFn:   cancel,
	})
	defer s.untrackTransfer(trID)

	cw := &countingResponseWriter{
		ResponseWriter: w,
		onBytes: func(totalWritten int64) {
			s.updateTransferProgress(trID, totalWritten)
		},
	}

	if !isAdmin && r.Method == http.MethodGet {
		cw.beforeBody = func(code int) error {
			if code == http.StatusPartialContent && isTinyRangeProbe(r, zr.Size()) {
				return nil
			}
			return s.claimDownloads(r.Context(), ownerID, spaceID, claims, "DOWNLOAD_ZIP", code)
		}
	}
	var zipReader io.ReadSeeker = zr
	clientIP := ratelimit.ExtractClientIP(r, s.Cfg)
	if wrapped := s.Bandwidth.WrapReader(dlCtx, zr, clientIP, false); wrapped != zr {
		zipReader = &throttledReadSeeker{rs: zr, tr: wrapped}
	}
	if latestMod.IsZero() {
		latestMod = time.Unix(0, 0)
	}

	http.ServeContent(cw, r, zipName, latestMod, zipReader)
}

func (s *Server) computeLeaseKey(r *http.Request, spaceID, targetID, actorKey string) string {
	// Scope resumption to the authenticated actor, including preview to save.
	// Client-supplied query parameters must not override the guest session.
	if actorKey != "" {
		return "s:" + crypto.HashToken(spaceID + ":" + targetID + ":" + actorKey)[:32]
	}
	ip := ratelimit.ExtractClientIP(r, s.Cfg)
	return "ip:" + crypto.HashToken(spaceID + ":" + targetID + ":" + ip + ":" + r.UserAgent())[:32]
}

func (s *Server) hasActiveLease(ctx context.Context, leaseKey string) bool {
	var c int
	_ = s.DB.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_leases WHERE lease_key = ? AND expires_at > ?`, leaseKey, time.Now().Unix()).Scan(&c)
	return c > 0
}

type downloadClaim struct {
	fileID, leaseKey string
}

var errDownloadLimit = errors.New("download limit reached")

// Charge an entire archive or nothing, using the latest counter and limit under
// the same write lock. A resumed request renews its lease without a second debit.
func (s *Server) claimDownloads(ctx context.Context, ownerID, spaceID string, claims []downloadClaim, action string, status int) error {
	// Record a whole-file request or the first range in a lease. Resuming
	// a range does not create an activity item per chunk. A download following
	// a preview is a distinct action but uses the same quota lease.
	record := status == http.StatusOK
	err := s.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		now := time.Now().Unix()
		leaseExp := now + 30*60
		var limit int64
		if err := tx.QueryRowContext(ctx, `SELECT max_downloads FROM spaces WHERE id = ?`, spaceID).Scan(&limit); err != nil {
			return err
		}
		for _, claim := range claims {
			res, err := tx.ExecContext(ctx, `
				UPDATE download_leases SET expires_at = ? WHERE lease_key = ? AND expires_at > ?`,
				leaseExp, claim.leaseKey, now)
			if err != nil {
				return err
			}
			if renewed, err := res.RowsAffected(); err != nil {
				return err
			} else if renewed != 0 {
				continue
			}
			record = true
			res, err = tx.ExecContext(ctx, `
				UPDATE files SET download_count = download_count + 1, updated_at = ?
				WHERE file_id = ? AND space_id = ? AND (? <= 0 OR download_count < ?)`,
				now, claim.fileID, spaceID, limit, limit)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil {
				return err
			} else if n == 0 {
				return errDownloadLimit
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO download_leases (lease_key, space_id, target_id, created_at, expires_at)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(lease_key) DO UPDATE SET created_at = excluded.created_at, expires_at = excluded.expires_at`,
				claim.leaseKey, spaceID, claim.fileID, now, leaseExp); err != nil {
				return err
			}
		}
		if record {
			kind, target := "space", spaceID
			if action != "DOWNLOAD_ZIP" {
				kind, target = "file", claims[0].fileID
			}
			_, err := tx.ExecContext(ctx, `
				INSERT INTO audit_events(id,event_type,actor,space_id,target_type,target_id,created_at)
				VALUES (?, ?, 'guest', ?, ?, ?, ?)`, crypto.NewID(), action, spaceID, kind, target, now)
			return err
		}
		return nil
	})
	if err == nil && record {
		// Owner-only: this is never sent to other guest sessions.
		s.Hub.Publish("user:"+ownerID, sse.Event{Type: "space_updated", Data: map[string]any{"space_id": spaceID}})
	}
	return err
}

func isTinyRangeProbe(r *http.Request, fileSize int64) bool {
	if r.Method != http.MethodGet || fileSize <= 65536 {
		return false
	}
	rng := strings.TrimSpace(r.Header.Get("Range"))
	if !strings.HasPrefix(rng, "bytes=") {
		return false
	}
	spec := strings.TrimPrefix(rng, "bytes=")
	if strings.Contains(spec, ",") {
		return false
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	start, err1 := strconv.ParseInt(parts[0], 10, 64)
	end, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil || end < start {
		return false
	}
	span := end - start + 1
	return start == 0 && span <= 4096
}

type countingResponseWriter struct {
	http.ResponseWriter
	status     int
	written    int64
	lastReport int64
	onBytes    func(int64)
	beforeBody func(int) error
	blocked    error
}

func (c *countingResponseWriter) Unwrap() http.ResponseWriter {
	return c.ResponseWriter
}

func (c *countingResponseWriter) WriteHeader(code int) {
	if c.status != 0 {
		return
	}
	// Let ServeContent resolve conditional GET and byte ranges first. Only a
	// successful response may consume a download, before headers leave the server.
	if c.beforeBody != nil && (code == http.StatusOK || code == http.StatusPartialContent) {
		if err := c.beforeBody(code); err != nil {
			c.blocked = err
			for _, key := range []string{"Content-Disposition", "Content-Length", "Content-Range", "Content-Type", "ETag", "Last-Modified", "Accept-Ranges"} {
				c.Header().Del(key)
			}
			if errors.Is(err, errDownloadLimit) {
				c.status = http.StatusGone
				writeError(c.ResponseWriter, c.status, "MAX_DOWNLOADS_REACHED", "所选文件已达到下载次数上限")
			} else {
				c.status = http.StatusInternalServerError
				writeError(c.ResponseWriter, c.status, "DB_ERR", "记录下载失败，请重试")
			}
			return
		}
	}
	c.status = code
	c.ResponseWriter.WriteHeader(code)
}

func (c *countingResponseWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.WriteHeader(http.StatusOK)
	}
	if c.blocked != nil {
		return 0, c.blocked
	}
	n, err := c.ResponseWriter.Write(p)
	c.written += int64(n)
	if c.onBytes != nil && c.written-c.lastReport >= 512*1024 {
		c.lastReport = c.written
		c.onBytes(c.written)
	}
	return n, err
}

type throttledReadSeeker struct {
	rs io.ReadSeeker
	tr io.Reader
}

func (t *throttledReadSeeker) Read(p []byte) (int, error) {
	return t.tr.Read(p)
}

func (t *throttledReadSeeker) Seek(offset int64, whence int) (int64, error) {
	return t.rs.Seek(offset, whence)
}
