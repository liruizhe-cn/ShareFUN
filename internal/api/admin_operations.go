package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"sharefun/internal/sse"
)

func (s *Server) handleAdminTransfers(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"transfers": s.listTransfersForOwner(sess.AdminID)})
}

func (s *Server) handleAdminAbortTransfer(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	id := r.PathValue("id")
	var found bool
	s.transfersMu.Lock()
	if tr, ok := s.transfers[id]; ok {
		if tr.OwnerID != sess.AdminID {
			s.transfersMu.Unlock()
			writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到进行中的传输任务")
			return
		}
		found = true
		if tr.cancelFn != nil {
			tr.cancelFn()
			delete(s.transfers, id)
			s.transfersMu.Unlock()
			writeJSON(w, http.StatusOK, map[string]any{"ok": true})
			return
		}
	}
	s.transfersMu.Unlock()

	var fileID, spaceID string
	if err := s.DB.Read.QueryRowContext(r.Context(), `
		SELECT u.file_id, u.space_id FROM upload_sessions u
		JOIN spaces s ON s.id = u.space_id
		WHERE u.upload_id = ? AND s.owner_id = ?`, id, sess.AdminID).Scan(&fileID, &spaceID); err == nil {
		if err := s.deleteFileInternal(r.Context(), spaceID, fileID, true); err != nil {
			writeError(w, http.StatusInternalServerError, "DB_ERR", "取消传输失败，请重试")
			return
		}
		s.untrackTransfer(id)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到进行中的传输任务")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAdminEvents(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	usage, _ := s.Store.GetUserUsage(r.Context(), sess.AdminID, sess.QuotaBytes)
	snap := map[string]any{
		"transfers": s.listTransfersForOwner(sess.AdminID),
		"usage":     usage,
	}
	if sess.IsOwner() {
		ds, _ := s.Store.DiskStats(r.Context())
		snap["disk"] = ds
	}
	s.Hub.ServeHTTP(w, r, "user:"+sess.AdminID, "user:"+sess.AdminID+":"+sess.SessionID, sse.Event{
		Type: "snapshot",
		Data: snap,
	})
}

func (s *Server) handleAdminGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.GetSettings())
}

func (s *Server) handleAdminPatchSettings(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	var req map[string]any
	if err := decodeJSON(r, &req, 64*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}

	allowed := map[string]bool{
		"max_storage_bytes":          true,
		"max_file_size_bytes":        true,
		"default_expiry_seconds":     true,
		"max_concurrent_uploads":     true,
		"max_concurrent_downloads":   true,
		"max_concurrent_zips":        true,
		"upload_rate_limit_bps":      true,
		"download_rate_limit_bps":    true,
		"master_mode":                true,
		"brand_name":                 true,
		"brand_subtitle":             true,
		"default_theme":              true,
		"auto_cleanup_grace_seconds": true,
		"min_free_disk_bytes":        true,
	}

	now := time.Now().Unix()
	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		for k, v := range req {
			if !allowed[k] {
				continue
			}
			var strVal string
			switch tv := v.(type) {
			case string:
				strVal = strings.TrimSpace(tv)
			case float64:
				strVal = strconv.FormatInt(int64(tv), 10)
			default:
				continue
			}
			if _, err := tx.ExecContext(r.Context(), `
				INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
				k, strVal, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "保存设置失败")
		return
	}
	s.loadSettings(r.Context())
	s.audit(r.Context(), "SETTINGS_UPDATE", sess.Username, "", "updated system settings")
	writeJSON(w, http.StatusOK, s.GetSettings())
}

func (s *Server) handleAdminCleanup(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	rep := s.Store.RunGCWithReport(r.Context())
	s.audit(r.Context(), "MAINTENANCE_CLEANUP", sess.Username, "", fmt.Sprintf("cleaned=%d reclaimed=%d failed_unlinks=%d", rep.CleanedItems, rep.ReclaimedBytes, rep.FailedUnlinks))
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handleAdminBackup(w http.ResponseWriter, r *http.Request) {
	sess := adminFromCtx(r.Context())
	ts := time.Now().UTC().Format("20060102T150405Z")
	filename := fmt.Sprintf("sharefun-%s.db", ts)
	dest := filepath.Join(s.Store.BackupDir, "auto", filename)
	if err := s.DB.BackupOnline(r.Context(), dest); err != nil {
		writeError(w, http.StatusInternalServerError, "BACKUP_ERR", "在线备份失败: "+err.Error())
		return
	}
	st, _ := os.Stat(dest)
	var size int64
	if st != nil {
		size = st.Size()
	}
	s.audit(r.Context(), "MAINTENANCE_BACKUP", sess.Username, "", filename)
	writeJSON(w, http.StatusOK, map[string]any{
		"filename": filename,
		"path":     dest,
		"size":     size,
		"scope":    "metadata_db_only",
	})
}
