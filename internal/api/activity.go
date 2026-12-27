package api

import (
	"net/http"
	"strings"
)

type activityEvent struct {
	ID        string `json:"id"`
	Timestamp int64  `json:"timestamp"`
	Action    string `json:"action"`
	Label     string `json:"label"`
	Mode      string `json:"mode"`
	Title     string `json:"title"`
	SpaceID   string `json:"space_id"`
	Filename  string `json:"filename,omitempty"`
}

// This is a workspace timeline, never a raw audit-log view. Membership and
// security logs, actor identities, token IDs and event details are not exposed.
// Permanent deletion also removes the title/filename from future projections.
func (s *Server) handleAdminActivity(w http.ResponseWriter, r *http.Request) {
	userID := adminFromCtx(r.Context()).AdminID
	q := r.URL.Query()
	query := `
		SELECT e.id, e.created_at, e.event_type, s.mode, s.title, s.id,
			COALESCE(f.original_name,''), COALESCE(t.role,'')
		FROM audit_events e
		JOIN spaces s ON s.id = e.space_id
		LEFT JOIN files f ON e.target_type = 'file' AND f.space_id = s.id
			AND f.file_id = e.target_id AND f.deleted_at IS NULL
		LEFT JOIN space_tokens t ON e.target_type = 'token' AND t.space_id = s.id AND t.id = e.target_id
		WHERE s.owner_id = ? AND e.outcome = 'ok'
		AND e.event_type IN ('SPACE_CREATE','SPACE_UPDATE','SPACE_TRASH','SPACE_RESTORE',
			'SPACE_FORWARD','SPACE_REOPEN','TOKEN_PAUSE','TOKEN_RESUME','TOKEN_ROTATE','TOKEN_REVOKE',
			'FILE_READY','FILE_TRASH','FILE_RESTORE','FILE_DELETE_PERMANENT','DOWNLOAD','PREVIEW','DOWNLOAD_ZIP')`
	args := []any{userID}
	if id := strings.TrimSpace(q.Get("space_id")); id != "" {
		query += " AND s.id = ?"
		args = append(args, id)
	}
	// Ordering by rowid within a second keeps a burst in commit order.
	query += " ORDER BY e.created_at DESC, e.rowid DESC LIMIT ?"
	args = append(args, parseLimit(q.Get("limit"), 30, 100))
	rows, err := s.DB.Read.QueryContext(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取传输动态")
		return
	}
	defer rows.Close()
	events := make([]activityEvent, 0)
	for rows.Next() {
		var e activityEvent
		var linkRole string
		if err := rows.Scan(&e.ID, &e.Timestamp, &e.Action, &e.Mode, &e.Title, &e.SpaceID, &e.Filename, &linkRole); err != nil {
			writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取一条传输动态")
			return
		}
		e.Action = strings.ToLower(e.Action)
		e.Label = activityLabel(e.Action, e.Mode, linkRole)
		events = append(events, e)
	}
	if rows.Err() != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "传输动态未读取完整，请重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func activityLabel(action, mode, role string) string {
	var link string
	switch role {
	case "upload":
		link = "上传链接"
	case "download":
		link = "下载链接"
	case "both":
		link = "双向链接"
	default:
		link = "链接"
	}
	switch action {
	case "file_ready":
		if mode == "receive" {
			return "已收到文件"
		}
		return "文件已就绪"
	case "download":
		return "访客发起下载"
	case "download_zip":
		return "访客发起打包下载"
	case "preview":
		return "访客请求预览"
	case "token_pause":
		return link + "已暂停"
	case "token_resume":
		return link + "已恢复"
	case "token_rotate":
		return link + "已更换"
	case "token_revoke":
		return link + "已撤销"
	case "space_create":
		return "已创建传输"
	case "space_update":
		return "已更新传输设置"
	case "space_reopen":
		return "已重新开放收件"
	case "space_forward":
		return "已创建转发链接"
	case "space_trash":
		return "传输已移入回收站"
	case "space_restore":
		return "已恢复传输"
	case "file_trash":
		return "文件已移入回收站"
	case "file_restore":
		return "已恢复文件"
	case "file_delete_permanent":
		return "已永久删除文件"
	}
	return "传输已更新"
}
