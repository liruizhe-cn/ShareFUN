package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"sharefun/internal/crypto"
	"sharefun/internal/sanitize"
	"sharefun/internal/storage"
)

const (
	defaultMemberQuotaBytes = int64(20 * 1024 * 1024 * 1024) // 20 GiB
	defaultInviteTTLSec     = int64(24 * 3600)
	minInviteTTLSec         = int64(300)
	maxInviteTTLSec         = int64(7 * 24 * 3600)
)

type PendingInviteSummary struct {
	ID        string `json:"id"`
	Purpose   string `json:"purpose"`
	ExpiresAt int64  `json:"expires_at"`
}

type InviteDTO struct {
	ID        string `json:"id"`
	Purpose   string `json:"purpose"`
	Token     string `json:"token"`
	Path      string `json:"path"`
	URL       string `json:"url"`
	ExpiresAt int64  `json:"expires_at"`
}

type UserDTO struct {
	ID                 string                `json:"id"`
	Username           string                `json:"username"`
	Role               string                `json:"role"`
	Status             string                `json:"status"`
	EffectiveStatus    string                `json:"effective_status"`
	Capabilities       UserCapabilities      `json:"capabilities"`
	QuotaBytes         int64                 `json:"quota_bytes"`
	MaxFileBytes       int64                 `json:"max_file_bytes"`
	MaxExpirySeconds   int64                 `json:"max_expiry_seconds"`
	ExpiresAt          *int64                `json:"expires_at"`
	SuspendedAt        *int64                `json:"suspended_at,omitempty"`
	TOTPEnabled        bool                  `json:"totp_enabled"`
	Usage              storage.UserUsage     `json:"usage"`
	ActiveSessionCount int                   `json:"active_session_count"`
	PendingInvite      *PendingInviteSummary `json:"pending_invite"`
	CreatedAt          int64                 `json:"created_at"`
	UpdatedAt          int64                 `json:"updated_at"`
}

func clampInviteTTL(v *int64) int64 {
	if v == nil || *v <= 0 {
		return defaultInviteTTLSec
	}
	if *v < minInviteTTLSec {
		return minInviteTTLSec
	}
	if *v > maxInviteTTLSec {
		return maxInviteTTLSec
	}
	return *v
}

func (s *Server) loadUserDTO(ctx context.Context, userID string) (*UserDTO, error) {
	var dto UserDTO
	var totp, canSend, canRecv, canRelay, canPerm int
	var sessVer int64
	var exp, susp sql.NullInt64
	err := s.DB.Read.QueryRowContext(ctx, `
		SELECT id, username, role, status, totp_enabled, session_version,
		       can_send, can_receive, can_relay, can_permanent_receive,
		       quota_bytes, max_file_bytes, max_expiry_seconds, expires_at, suspended_at,
		       created_at, updated_at
		FROM admins WHERE id = ?`, userID).Scan(
		&dto.ID, &dto.Username, &dto.Role, &dto.Status, &totp, &sessVer,
		&canSend, &canRecv, &canRelay, &canPerm,
		&dto.QuotaBytes, &dto.MaxFileBytes, &dto.MaxExpirySeconds, &exp, &susp,
		&dto.CreatedAt, &dto.UpdatedAt)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	dto.TOTPEnabled = totp == 1
	dto.Capabilities = UserCapabilities{
		CanSend:             canSend == 1,
		CanReceive:          canRecv == 1,
		CanRelay:            canRelay == 1,
		CanPermanentReceive: canPerm == 1,
	}
	dto.EffectiveStatus = dto.Status
	if exp.Valid {
		v := exp.Int64
		dto.ExpiresAt = &v
		if dto.Status != "suspended" && v <= now {
			dto.EffectiveStatus = "expired"
		}
	}
	if susp.Valid {
		v := susp.Int64
		dto.SuspendedAt = &v
	}

	dto.Usage, err = s.Store.GetUserUsage(ctx, userID, dto.QuotaBytes)
	if err != nil {
		return nil, err
	}
	if dto.EffectiveStatus == "suspended" || dto.EffectiveStatus == "expired" {
		dto.Usage.ActiveLinkCount = 0
		dto.Usage.ActiveSpaceCount = 0
		return &dto, nil
	}
	_ = s.DB.Read.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM admin_sessions
		WHERE admin_id = ? AND pending_2fa = 0 AND session_version = ? AND expires_at > ?`,
		userID, sessVer, now).Scan(&dto.ActiveSessionCount)

	var invID, invPurpose string
	var invExp int64
	if s.DB.Read.QueryRowContext(ctx, `
		SELECT id, purpose, expires_at FROM user_invites
		WHERE user_id = ? AND consumed_at IS NULL AND revoked_at IS NULL AND expires_at > ?
		ORDER BY created_at DESC LIMIT 1`, userID, now).Scan(&invID, &invPurpose, &invExp) == nil {
		dto.PendingInvite = &PendingInviteSummary{
			ID:        invID,
			Purpose:   invPurpose,
			ExpiresAt: invExp,
		}
	}
	return &dto, nil
}

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	statusFilter := strings.TrimSpace(r.URL.Query().Get("status"))
	limit := parseLimit(r.URL.Query().Get("limit"), 50, 200)
	curTS, curID, hasCursor := parseCursor(r.URL.Query().Get("cursor"))
	now := time.Now().Unix()

	query := `SELECT id, created_at FROM admins WHERE 1=1`
	var args []any
	if q != "" {
		like := "%" + strings.ToLower(q) + "%"
		query += ` AND (normalized_username LIKE ? OR LOWER(username) LIKE ?)`
		args = append(args, like, like)
	}
	switch statusFilter {
	case "active":
		query += ` AND status = 'active' AND (expires_at IS NULL OR expires_at > ?)`
		args = append(args, now)
	case "pending":
		query += ` AND status = 'pending' AND (expires_at IS NULL OR expires_at > ?)`
		args = append(args, now)
	case "suspended":
		query += ` AND status = 'suspended'`
	case "expired":
		query += ` AND status != 'suspended' AND expires_at IS NOT NULL AND expires_at <= ?`
		args = append(args, now)
	}
	var total int
	_ = s.DB.Read.QueryRowContext(r.Context(), strings.Replace(query, "SELECT id, created_at", "SELECT COUNT(*)", 1), args...).Scan(&total)

	if hasCursor {
		// Include the role bucket in the keyset. The owner is pinned before
		// all members regardless of account creation time.
		query += ` AND ((role = 'owner'), created_at, id) <
			(COALESCE((SELECT role = 'owner' FROM admins WHERE id = ?), 0), ?, ?)`
		args = append(args, curID, curTS, curID)
	}
	query += ` ORDER BY CASE WHEN role = 'owner' THEN 0 ELSE 1 END, created_at DESC, id DESC LIMIT ?`
	args = append(args, limit+1)

	rows, err := s.DB.Read.QueryContext(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "查询成员列表失败")
		return
	}
	type urow struct {
		id        string
		createdAt int64
	}
	var ids []urow
	for rows.Next() {
		var u urow
		if rows.Scan(&u.id, &u.createdAt) == nil {
			ids = append(ids, u)
		}
	}
	rows.Close()

	hasMore := false
	if len(ids) > limit {
		hasMore = true
		ids = ids[:limit]
	}

	items := make([]UserDTO, 0, len(ids))
	for _, it := range ids {
		if dto, err := s.loadUserDTO(r.Context(), it.id); err == nil {
			items = append(items, *dto)
		}
	}
	var nextCursor string
	if hasMore && len(ids) > 0 {
		last := ids[len(ids)-1]
		nextCursor = fmt.Sprintf("%d:%s", last.createdAt, last.id)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"users":       items,
		"total":       total,
		"next_cursor": nextCursor,
		"has_more":    hasMore,
	})
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	owner := adminFromCtx(r.Context())
	var req struct {
		Username            string `json:"username"`
		QuotaBytes          *int64 `json:"quota_bytes"`
		CanSend             *bool  `json:"can_send"`
		CanReceive          *bool  `json:"can_receive"`
		CanRelay            *bool  `json:"can_relay"`
		CanPermanentReceive *bool  `json:"can_permanent_receive"`
		MaxFileBytes        *int64 `json:"max_file_bytes"`
		MaxExpirySeconds    *int64 `json:"max_expiry_seconds"`
		ExpiresAt           *int64 `json:"expires_at"`
		InviteTTLSeconds    *int64 `json:"invite_ttl_seconds"`
	}
	if err := decodeJSON(r, &req, 32*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	username, normUser, err := sanitize.NormalizeUsername(req.Username)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_USERNAME", "用户名需为 2-64 位且不能包含空白或控制字符")
		return
	}

	quota := defaultMemberQuotaBytes
	if req.QuotaBytes != nil {
		if *req.QuotaBytes < -1 {
			writeError(w, http.StatusBadRequest, "INVALID_PARAM", "空间配额参数无效")
			return
		}
		quota = *req.QuotaBytes
	}
	maxFile := int64(-1)
	if req.MaxFileBytes != nil {
		if *req.MaxFileBytes < -1 || *req.MaxFileBytes == 0 {
			writeError(w, http.StatusBadRequest, "INVALID_PARAM", "单文件上限参数无效")
			return
		}
		maxFile = *req.MaxFileBytes
	}
	maxExp := int64(-1)
	if req.MaxExpirySeconds != nil {
		if *req.MaxExpirySeconds < -1 || *req.MaxExpirySeconds == 0 {
			writeError(w, http.StatusBadRequest, "INVALID_PARAM", "链接最长有效期参数无效")
			return
		}
		maxExp = *req.MaxExpirySeconds
	}

	now := time.Now().Unix()
	var expVal sql.NullInt64
	if req.ExpiresAt != nil && *req.ExpiresAt > 0 {
		if *req.ExpiresAt <= now {
			writeError(w, http.StatusBadRequest, "INVALID_PARAM", "账号有效期必须晚于当前时间")
			return
		}
		expVal = sql.NullInt64{Int64: *req.ExpiresAt, Valid: true}
	}

	canSend := 1
	if req.CanSend != nil && !*req.CanSend {
		canSend = 0
	}
	canRecv := 1
	if req.CanReceive != nil && !*req.CanReceive {
		canRecv = 0
	}
	canRelay := 1
	if req.CanRelay != nil && !*req.CanRelay {
		canRelay = 0
	}
	canPerm := 0
	if req.CanPermanentReceive != nil && *req.CanPermanentReceive {
		canPerm = 1
	}

	rawTok, tokHash, err := crypto.NewCapabilityToken(crypto.PrefixUserActivate)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "TOKEN_ERR", "生成邀请链接失败")
		return
	}
	userID := crypto.NewID()
	inviteID := crypto.NewID()
	inviteExp := now + clampInviteTTL(req.InviteTTLSeconds)

	var conflict bool
	err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM admins WHERE normalized_username = ?`, normUser).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			conflict = true
			return errors.New("username taken")
		}
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO admins (
				id, username, normalized_username, password_hash,
				role, status, can_send, can_receive, can_relay, can_permanent_receive,
				quota_bytes, max_file_bytes, max_expiry_seconds, expires_at,
				session_version, created_by, totp_enabled, last_totp_step, created_at, updated_at
			) VALUES (?, ?, ?, '!pending', 'member', 'pending', ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, 0, 0, ?, ?)`,
			userID, username, normUser, canSend, canRecv, canRelay, canPerm,
			quota, maxFile, maxExp, expVal, owner.AdminID, now, now); err != nil {
			return err
		}
		_, err := tx.ExecContext(r.Context(), `
			INSERT INTO user_invites (id, user_id, purpose, token_hash, expires_at, created_by, created_at)
			VALUES (?, ?, 'activate', ?, ?, ?, ?)`,
			inviteID, userID, tokHash, inviteExp, owner.AdminID, now)
		return err
	})
	if conflict {
		writeError(w, http.StatusConflict, "USERNAME_TAKEN", "用户名已存在，请换一个名称")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "创建成员账号失败")
		return
	}

	detail, _ := json.Marshal(map[string]any{"quota_bytes": quota, "invite_id": inviteID})
	s.auditAction(r.Context(), "USER_CREATED", owner.AdminID, owner.Username, "user", userID, "", "ok", string(detail))
	s.auditAction(r.Context(), "USER_INVITE_ISSUED", owner.AdminID, owner.Username, "invite", inviteID, "", "ok", `{"purpose":"activate"}`)

	userDTO, _ := s.loadUserDTO(r.Context(), userID)
	invPath := "/invite/" + rawTok
	writeJSON(w, http.StatusCreated, map[string]any{
		"user": userDTO,
		"invite": InviteDTO{
			ID:        inviteID,
			Purpose:   "activate",
			Token:     rawTok,
			Path:      invPath,
			URL:       s.basePublicURL(r) + invPath,
			ExpiresAt: inviteExp,
		},
	})
}

func (s *Server) handleAdminPatchUser(w http.ResponseWriter, r *http.Request) {
	owner := adminFromCtx(r.Context())
	targetID := r.PathValue("id")

	var role string
	if err := s.DB.Read.QueryRowContext(r.Context(), `SELECT role FROM admins WHERE id = ?`, targetID).Scan(&role); err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到该成员账号")
		return
	}

	var req struct {
		QuotaBytes          *int64 `json:"quota_bytes"`
		CanSend             *bool  `json:"can_send"`
		CanReceive          *bool  `json:"can_receive"`
		CanRelay            *bool  `json:"can_relay"`
		CanPermanentReceive *bool  `json:"can_permanent_receive"`
		MaxFileBytes        *int64 `json:"max_file_bytes"`
		MaxExpirySeconds    *int64 `json:"max_expiry_seconds"`
		ExpiresAt           *int64 `json:"expires_at"`
		ClearExpiresAt      bool   `json:"clear_expires_at"`
	}
	if err := decodeJSON(r, &req, 32*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	if role == "owner" {
		if (req.CanSend != nil && !*req.CanSend) ||
			(req.CanReceive != nil && !*req.CanReceive) ||
			(req.CanRelay != nil && !*req.CanRelay) ||
			(req.CanPermanentReceive != nil && !*req.CanPermanentReceive) ||
			(req.ExpiresAt != nil && *req.ExpiresAt > 0) {
			writeError(w, http.StatusBadRequest, "OWNER_PROTECTED", "不能禁用主人账号的核心权限或设置过期时间")
			return
		}
	}
	if req.QuotaBytes != nil && *req.QuotaBytes < -1 {
		writeError(w, http.StatusBadRequest, "INVALID_PARAM", "空间配额参数无效")
		return
	}
	if req.MaxFileBytes != nil && (*req.MaxFileBytes < -1 || *req.MaxFileBytes == 0) {
		writeError(w, http.StatusBadRequest, "INVALID_PARAM", "单文件上限参数无效")
		return
	}
	if req.MaxExpirySeconds != nil && (*req.MaxExpirySeconds < -1 || *req.MaxExpirySeconds == 0) {
		writeError(w, http.StatusBadRequest, "INVALID_PARAM", "链接最长有效期参数无效")
		return
	}

	now := time.Now().Unix()
	changed := make([]string, 0)
	var expired bool
	err := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		if req.ClearExpiresAt || req.ExpiresAt != nil {
			var err error
			expired, err = revokeExpiredMemberTx(r.Context(), tx, targetID)
			if err != nil {
				return err
			}
		}
		if req.QuotaBytes != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET quota_bytes = ?, updated_at = ? WHERE id = ?`, *req.QuotaBytes, now, targetID); err != nil {
				return err
			}
			changed = append(changed, "quota_bytes")
		}
		if req.CanSend != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET can_send = ?, updated_at = ? WHERE id = ?`, boolToInt(*req.CanSend), now, targetID); err != nil {
				return err
			}
			changed = append(changed, "can_send")
		}
		if req.CanReceive != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET can_receive = ?, updated_at = ? WHERE id = ?`, boolToInt(*req.CanReceive), now, targetID); err != nil {
				return err
			}
			changed = append(changed, "can_receive")
		}
		if req.CanRelay != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET can_relay = ?, updated_at = ? WHERE id = ?`, boolToInt(*req.CanRelay), now, targetID); err != nil {
				return err
			}
			changed = append(changed, "can_relay")
		}
		if req.CanPermanentReceive != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET can_permanent_receive = ?, updated_at = ? WHERE id = ?`, boolToInt(*req.CanPermanentReceive), now, targetID); err != nil {
				return err
			}
			changed = append(changed, "can_permanent_receive")
		}
		if req.MaxFileBytes != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET max_file_bytes = ?, updated_at = ? WHERE id = ?`, *req.MaxFileBytes, now, targetID); err != nil {
				return err
			}
			changed = append(changed, "max_file_bytes")
		}
		if req.MaxExpirySeconds != nil {
			if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET max_expiry_seconds = ?, updated_at = ? WHERE id = ?`, *req.MaxExpirySeconds, now, targetID); err != nil {
				return err
			}
			changed = append(changed, "max_expiry_seconds")
		}
		if req.ClearExpiresAt || req.ExpiresAt != nil {
			var expiry sql.NullInt64
			if !req.ClearExpiresAt && req.ExpiresAt != nil && *req.ExpiresAt > 0 {
				expiry = sql.NullInt64{Int64: *req.ExpiresAt, Valid: true}
			}
			if _, err := tx.ExecContext(r.Context(), `UPDATE admins SET expires_at = ?, updated_at = ? WHERE id = ?`, expiry, now, targetID); err != nil {
				return err
			}
			changed = append(changed, "expires_at")
			if !expired && expiry.Valid && expiry.Int64 <= now {
				var err error
				expired, err = revokeExpiredMemberTx(r.Context(), tx, targetID)
				return err
			}
		}
		return nil
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "更新成员配置失败")
		return
	}

	if expired {
		s.disconnectExpiredMember(r.Context(), targetID)
	}

	detail, _ := json.Marshal(map[string]any{"changed_fields": changed})
	s.auditAction(r.Context(), "USER_UPDATED", owner.AdminID, owner.Username, "user", targetID, "", "ok", string(detail))
	userDTO, _ := s.loadUserDTO(r.Context(), targetID)
	writeJSON(w, http.StatusOK, map[string]any{"user": userDTO})
}
