package api

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"time"

	"sharefun/internal/crypto"
	"sharefun/internal/ratelimit"
	"sharefun/internal/sanitize"
	"sharefun/internal/sse"
	"sharefun/internal/storage"
)

const (
	guestCookieLegacy   = "sf_guest_session"
	guestCookieDownload = "sf_guest_dl"
	guestCookieUpload   = "sf_guest_up"
	guestCookieRoom     = "sf_guest_rm"

	guestSessionWindowSec    = int64(24 * 3600) // 24h sliding window
	guestSessionMaxRenewSec  = int64(72 * 3600) // 72h max renewal (aligned with StagingTTL)
	guestSessionRenewTrigger = int64(12 * 3600)
)

func guestCookieNameForRole(role string) string {
	switch role {
	case "download":
		return guestCookieDownload
	case "upload":
		return guestCookieUpload
	case "both":
		return guestCookieRoom
	default:
		return guestCookieLegacy
	}
}

type apiErr struct {
	status int
	code   string
	msg    string
}

type guestContext struct {
	SessionID    string
	TokenID      string
	SpaceID      string
	OwnerID      string
	Mode         string
	Role         string // "download" | "upload" | "both"
	Bidirect     bool
	TokenPaused  bool
	SpaceStatus  string
	IntakeState  string
	MaxDownloads int64
}

type resolveOpts struct {
	ExpectedSpaceID string
	PreferredRoles  []string
	StrictRole      string
}

// handleGuestUnlock validates a capability token (+ optional passcode), creates or reuses a space+role-scoped session,
// sets a role-scoped HttpOnly SameSite=Lax cookie pinned to /api/v1/g/<spaceID>/ (so Relay /u/ and /d/ tabs coexist in one browser!),
// and returns the session token + role-appropriate metadata.
func (s *Server) handleGuestUnlock(w http.ResponseWriter, r *http.Request) {
	st := s.GetSettings()
	if st.MasterMode == "maintenance" {
		writeError(w, http.StatusServiceUnavailable, "MAINTENANCE", "ShareFUN 正在短暂休眠维护中，文件依然安全，请稍后再访问")
		return
	}

	var req struct {
		Token                string `json:"token"`
		Passcode             string `json:"passcode"`
		ExistingSessionToken string `json:"existing_session_token"`
	}
	if err := decodeJSON(r, &req, 16*1024); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	rawTok := strings.TrimSpace(req.Token)
	if rawTok == "" {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "找不到这个链接")
		return
	}
	tokHash := crypto.HashToken(rawTok)

	var tokenID, spaceID, ownerID, ownerStatus, role, mode, receivePolicy, title, note, status, intakeState string
	var revAt, pausedAt, expiresAt, trashedAt, batchClosedAt, ownerExpiresAt sql.NullInt64
	var passHash, claimedBy sql.NullString
	var bidir, oneTime int
	var maxTotalBytes, maxFileBytes, maxFiles, maxDownloads, usedBytes, reservedBytes, ownerQuotaBytes, ownerMaxFileBytes int64

	err := s.DB.Read.QueryRowContext(r.Context(), `
		SELECT t.id, t.space_id, s.owner_id, a.status, a.expires_at, a.quota_bytes, a.max_file_bytes,
		       t.role, t.revoked_at, t.paused_at,
		       s.mode, s.bidirectional, s.receive_policy, s.title, s.note,
		       s.passcode_hash, s.status, s.intake_state, s.expires_at, s.trashed_at,
		       s.one_time_consumed, s.claimed_by_session_id, s.batch_closed_at,
		       s.max_total_bytes, s.max_file_bytes, s.max_files, s.max_downloads, s.used_bytes, s.reserved_bytes
		FROM space_tokens t
		JOIN spaces s ON s.id = t.space_id
		JOIN admins a ON a.id = s.owner_id
		WHERE t.token_hash = ?`, tokHash).Scan(
		&tokenID, &spaceID, &ownerID, &ownerStatus, &ownerExpiresAt, &ownerQuotaBytes, &ownerMaxFileBytes,
		&role, &revAt, &pausedAt,
		&mode, &bidir, &receivePolicy, &title, &note,
		&passHash, &status, &intakeState, &expiresAt, &trashedAt,
		&oneTime, &claimedBy, &batchClosedAt,
		&maxTotalBytes, &maxFileBytes, &maxFiles, &maxDownloads, &usedBytes, &reservedBytes)
	if err != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "找不到这个链接，请核对网址是否完整")
		return
	}

	now := time.Now().Unix()
	if ownerStatus == "suspended" {
		writeError(w, http.StatusGone, "OWNER_SUSPENDED", "分享者账号已停用，此链接暂时不可用")
		return
	}
	if ownerExpiresAt.Valid && ownerExpiresAt.Int64 <= now {
		s.enforceUserExpired(r.Context(), ownerID)
		writeError(w, http.StatusGone, "OWNER_EXPIRED", "分享者账号已过期，此链接不再可用")
		return
	}
	if ownerStatus != "active" {
		writeError(w, http.StatusGone, "LINK_REVOKED", "此链接不可用")
		return
	}
	if revAt.Valid || status == "revoked" || trashedAt.Valid {
		writeError(w, http.StatusGone, "LINK_REVOKED", "分享者已主动关闭此链接")
		return
	}
	if status == "expired" || (expiresAt.Valid && expiresAt.Int64 <= now) {
		writeError(w, http.StatusGone, "LINK_EXPIRED", "这个链接已过期，请联系分享者获取新链接")
		return
	}
	if mode == "receive" && receivePolicy == "one_time" && (oneTime == 1 || batchClosedAt.Valid) && role == "upload" {
		writeError(w, http.StatusGone, "ONE_TIME_CONSUMED", "这个一次性收件链接已完成使用并自动关闭")
		return
	}

	// Passcode gate (verify BEFORE revealing any title/files/metadata)
	if passHash.Valid && passHash.String != "" {
		if strings.TrimSpace(req.Passcode) == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error":             "PASSCODE_REQUIRED",
				"message":           "请输入提取码以继续访问",
				"requires_passcode": true,
				"mode":              mode,
				"role":              role,
			})
			return
		}
		ip := ratelimit.ExtractClientIP(r, s.Cfg)
		tokKey := "pc:tok:" + tokenID
		ipKey := "pc:ip:" + ip
		if ok, retry := s.passcodeFailures.Check(tokKey); !ok {
			w.Header().Set("Retry-After", itoa(int(retry.Seconds())+1))
			writeError(w, http.StatusTooManyRequests, "PASSCODE_LOCKED", "提取码尝试次数过多，请稍后再试")
			return
		}
		if ok, retry := s.passcodeFailures.Check(ipKey); !ok {
			w.Header().Set("Retry-After", itoa(int(retry.Seconds())+1))
			writeError(w, http.StatusTooManyRequests, "PASSCODE_LOCKED", "尝试次数过多，请稍后再试")
			return
		}
		valid, verErr := crypto.VerifyPassword(r.Context(), strings.TrimSpace(req.Passcode), passHash.String)
		if verErr != nil {
			writeError(w, http.StatusServiceUnavailable, "AUTH_BUSY", "验证服务繁忙，请稍后重试")
			return
		}
		if !valid {
			s.passcodeFailures.RecordFailure(tokKey)
			s.passcodeFailures.RecordFailure(ipKey)
			writeError(w, http.StatusForbidden, "INVALID_PASSCODE", "提取码不对，请核对后再试")
			return
		}
		s.passcodeFailures.Reset(tokKey)
		s.passcodeFailures.Reset(ipKey)
	}

	// Reuse existing valid session for this exact space + token across page reloads
	cookieName := guestCookieNameForRole(role)
	var sessionID, rawSessionCookie string
	candidateSess := strings.TrimSpace(req.ExistingSessionToken)
	if candidateSess == "" {
		candidateSess = strings.TrimSpace(r.Header.Get("X-ShareFun-Guest-Session"))
	}
	if candidateSess == "" {
		if existingCookie, err := r.Cookie(cookieName); err == nil {
			candidateSess = existingCookie.Value
		}
	}
	if candidateSess != "" {
		ch := crypto.HashToken(candidateSess)
		var existingID, existingSpace, existingTok string
		var existingExp, existingRenew int64
		if s.DB.Read.QueryRowContext(r.Context(), `
			SELECT id, space_id, token_id, expires_at, renewable_until
			FROM guest_sessions WHERE cookie_hash = ? AND MAX(expires_at, renewable_until) > ?`,
			ch, now).Scan(&existingID, &existingSpace, &existingTok, &existingExp, &existingRenew) == nil && existingSpace == spaceID && existingTok == tokenID {
			sessionID = existingID
			rawSessionCookie = candidateSess
			if existingExp < now+guestSessionRenewTrigger && now < existingRenew {
				newExp := now + guestSessionWindowSec
				if newExp > existingRenew {
					newExp = existingRenew
				}
				_ = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
					_, err := tx.ExecContext(r.Context(), `UPDATE guest_sessions SET expires_at = ? WHERE id = ?`, newExp, sessionID)
					return err
				})
			}
		}
	}

	if sessionID == "" {
		rawSessTok, cookieHash, err := crypto.NewSessionToken()
		if err != nil {
			writeError(w, http.StatusInternalServerError, "SESSION_ERR", "创建访问会话失败")
			return
		}
		sessionID = crypto.NewID()
		rawSessionCookie = rawSessTok
		err = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(r.Context(), `
				INSERT INTO guest_sessions (id, space_id, token_id, role, cookie_hash, created_at, expires_at, renewable_until)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				sessionID, spaceID, tokenID, role, cookieHash, now, now+guestSessionWindowSec, now+guestSessionMaxRenewSec)
			return err
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "SESSION_ERR", "保存访问会话失败")
			return
		}
	}

	// Role-scoped AND Space-scoped HttpOnly SameSite=Lax cookie pinned strictly to /api/v1/g/<spaceID>/!
	// Opening /u/<tok> sets sf_guest_up and NEVER overwrites sf_guest_dl set by /d/<tok>!
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    rawSessionCookie,
		Path:     "/api/v1/g/" + spaceID + "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   ratelimit.IsRequestHTTPS(r, s.Cfg),
		MaxAge:   int(guestSessionWindowSec),
	})

	meta := s.buildGuestMetaDTO(r.Context(), ownerID, ownerQuotaBytes, ownerMaxFileBytes, spaceID, sessionID, role, mode, bidir == 1, pausedAt.Valid, receivePolicy, title, note, status, intakeState, expiresAt, claimedBy, batchClosedAt, oneTime == 1, maxTotalBytes, maxFileBytes, maxFiles, maxDownloads, usedBytes, reservedBytes)
	writeJSON(w, http.StatusOK, map[string]any{
		"space_id":      spaceID,
		"session_id":    sessionID,
		"session_token": rawSessionCookie,
		"role":          role,
		"mode":          mode,
		"bidirectional": bidir == 1,
		"meta":          meta,
	})
}

func quantizeCapacityTier(bytes int64) int64 {
	if bytes <= 0 {
		return 0
	}
	tiers := []int64{
		50 << 20,  // 50 MB
		256 << 20, // 256 MB
		1 << 30,   // 1 GB
		5 << 30,   // 5 GB
		20 << 30,  // 20 GB
		50 << 30,  // 50 GB
		100 << 30, // 100 GB
		250 << 30, // 250 GB
		500 << 30, // 500 GB
		1 << 40,   // 1 TB
	}
	chosen := int64(10 << 20)
	for _, t := range tiers {
		if bytes >= t {
			chosen = t
		}
	}
	return chosen
}

func (s *Server) buildGuestMetaDTO(
	ctx context.Context,
	ownerID string,
	ownerQuotaBytes, ownerMaxFileBytes int64,
	spaceID, sessionID, role, mode string,
	bidir, tokenPaused bool,
	receivePolicy, title, note, status, intakeState string,
	expiresAt sql.NullInt64,
	claimedBy sql.NullString,
	batchClosedAt sql.NullInt64,
	oneTimeConsumed bool,
	maxTotalBytes, maxFileBytes, maxFiles, maxDownloads, usedBytes, reservedBytes int64,
) map[string]any {
	st := s.GetSettings()
	effectiveMaxFile := storage.StrictestPositive(st.MaxFileSizeBytes, ownerMaxFileBytes, maxFileBytes)
	var expPtr *int64
	if expiresAt.Valid {
		v := expiresAt.Int64
		expPtr = &v
	}

	oneTimeState := ""
	if mode == "receive" && receivePolicy == "one_time" {
		switch {
		case oneTimeConsumed || batchClosedAt.Valid:
			oneTimeState = "closed"
		case !claimedBy.Valid || claimedBy.String == "":
			oneTimeState = "open"
		case claimedBy.String == sessionID:
			oneTimeState = "claimed_by_you"
		default:
			oneTimeState = "claimed_by_other"
		}
	}

	acceptingUploads := (role == "upload" || role == "both") &&
		status == "active" &&
		intakeState == "open" &&
		!tokenPaused &&
		st.MasterMode == "normal" &&
		(oneTimeState == "" || oneTimeState == "open" || oneTimeState == "claimed_by_you")

	// Coarse capacity indicator (protects blind dropbox privacy — never leaks exact disk bytes or others' usage)
	capacityState := "available"
	var capacityTier int64
	if role == "upload" || role == "both" {
		if ds, err := s.Store.DiskStats(ctx); err == nil {
			headroom := ds.EffectiveAvail - ds.SafetyFloorBytes
			if headroom < 0 {
				headroom = 0
			}
			if st.MaxStorageBytes > 0 {
				globalRem := st.MaxStorageBytes - ds.UsedByShareFun - ds.ReservedBytes
				if globalRem < 0 {
					globalRem = 0
				}
				if globalRem < headroom {
					headroom = globalRem
				}
			}
			if ownerQuotaBytes >= 0 {
				if u, uErr := s.Store.GetUserUsage(ctx, ownerID, ownerQuotaBytes); uErr == nil {
					ownerRem := ownerQuotaBytes - u.LogicalUsedBytes - u.ReservedBytes
					if ownerRem < 0 {
						ownerRem = 0
					}
					if ownerRem < headroom {
						headroom = ownerRem
					}
				}
			}
			if maxTotalBytes > 0 {
				spaceRem := maxTotalBytes - usedBytes - reservedBytes
				if spaceRem < 0 {
					spaceRem = 0
				}
				if spaceRem < headroom {
					headroom = spaceRem
				}
			}
			if ds.HardWatermarkHit || headroom <= 0 {
				capacityState = "full"
				capacityTier = 0
				acceptingUploads = false
			} else if ds.LowDiskWarning || headroom < (256<<20) {
				capacityState = "tight"
				capacityTier = quantizeCapacityTier(headroom)
			} else {
				capacityState = "available"
				capacityTier = quantizeCapacityTier(headroom)
			}
		}
	}

	// BLIND DROPBOX PROOF: upload-only roles receive STRICTLY minimized metadata
	// with ZERO global file counts, ZERO exact used_bytes, and ZERO other uploaders' info!
	dto := map[string]any{
		"space_id":          spaceID,
		"mode":              mode,
		"role":              role,
		"bidirectional":     bidir,
		"receive_policy":    receivePolicy,
		"title":             title,
		"note":              note,
		"status":            status,
		"intake_state":      intakeState,
		"token_paused":      tokenPaused,
		"expires_at":        expPtr,
		"accepting_uploads": acceptingUploads,
		"max_file_bytes":    effectiveMaxFile,
		"brand_name":        st.BrandName,
		"brand_subtitle":    st.BrandSubtitle,
		"master_mode":       st.MasterMode,
	}
	if oneTimeState != "" {
		dto["one_time_state"] = oneTimeState
	}
	if role == "download" || role == "both" {
		dto["max_downloads"] = maxDownloads
	}
	// The recipient only learns whether to keep waiting. No other capability,
	// participant metadata, counts or identifiers cross the role boundary.
	if mode == "relay" && !bidir && role == "download" {
		var remaining, active int
		err := s.DB.Read.QueryRowContext(ctx, `
			SELECT COUNT(*), COUNT(*) FILTER (WHERE paused_at IS NULL)
			FROM space_tokens WHERE space_id = ? AND role = 'upload' AND revoked_at IS NULL`,
			spaceID).Scan(&remaining, &active)
		if err == nil {
			closed := remaining == 0 || intakeState == "closed"
			dto["upload_closed"] = closed
			dto["upload_paused"] = !closed && (active == 0 || intakeState == "paused" || st.MasterMode == "pause_uploads")
		}
	}
	if role == "upload" || role == "both" {
		dto["max_files"] = maxFiles
		dto["capacity_state"] = capacityState
		dto["receivable_capacity_tier_bytes"] = capacityTier
	}
	return dto
}

func (s *Server) lookupGuestSessionToken(ctx context.Context, rawSessionVal, expectedSpaceID string) (*guestContext, *apiErr) {
	now := time.Now().Unix()
	ch := crypto.HashToken(rawSessionVal)
	var gc guestContext
	var bidir, oneTime int
	var receivePolicy, ownerStatus string
	var revAt, pausedAt, expiresAt, trashedAt, batchClosedAt, ownerExpiresAt sql.NullInt64
	var sessExp, sessRenew int64
	err := s.DB.Read.QueryRowContext(ctx, `
		SELECT gs.id, gs.token_id, gs.space_id, s.owner_id, a.status, a.expires_at,
		       gs.role, gs.expires_at, gs.renewable_until,
		       s.mode, s.bidirectional, s.receive_policy, s.status, s.intake_state, s.expires_at, s.trashed_at,
		       s.one_time_consumed, s.batch_closed_at, t.revoked_at, t.paused_at, s.max_downloads
		FROM guest_sessions gs
		JOIN space_tokens t ON t.id = gs.token_id
		JOIN spaces s ON s.id = gs.space_id
		JOIN admins a ON a.id = s.owner_id
		WHERE gs.cookie_hash = ? AND MAX(gs.expires_at, gs.renewable_until) > ?`, ch, now).Scan(
		&gc.SessionID, &gc.TokenID, &gc.SpaceID, &gc.OwnerID, &ownerStatus, &ownerExpiresAt,
		&gc.Role, &sessExp, &sessRenew,
		&gc.Mode, &bidir, &receivePolicy, &gc.SpaceStatus, &gc.IntakeState, &expiresAt, &trashedAt,
		&oneTime, &batchClosedAt, &revAt, &pausedAt, &gc.MaxDownloads)
	if err != nil {
		return nil, nil
	}
	if expectedSpaceID != "" && gc.SpaceID != expectedSpaceID {
		return nil, &apiErr{http.StatusForbidden, "FORBIDDEN_SPACE", "无权访问此空间"}
	}
	if ownerStatus == "suspended" {
		return nil, &apiErr{http.StatusGone, "OWNER_SUSPENDED", "分享者账号已停用，此链接暂时不可用"}
	}
	if ownerExpiresAt.Valid && ownerExpiresAt.Int64 <= now {
		s.enforceUserExpired(ctx, gc.OwnerID)
		return nil, &apiErr{http.StatusGone, "OWNER_EXPIRED", "分享者账号已过期，此链接不再可用"}
	}
	if ownerStatus != "active" || revAt.Valid || gc.SpaceStatus == "revoked" || trashedAt.Valid {
		return nil, &apiErr{http.StatusGone, "LINK_REVOKED", "此链接已被关闭"}
	}
	if gc.SpaceStatus == "expired" || (expiresAt.Valid && expiresAt.Int64 <= now) {
		return nil, &apiErr{http.StatusGone, "LINK_EXPIRED", "此链接已过期"}
	}
	if gc.Mode == "receive" && receivePolicy == "one_time" && (oneTime == 1 || batchClosedAt.Valid) && gc.Role == "upload" {
		return nil, &apiErr{http.StatusGone, "ONE_TIME_CONSUMED", "此一次性链接已完成使用"}
	}
	gc.Bidirect = bidir == 1
	gc.TokenPaused = pausedAt.Valid

	// Sliding 24h renewal up to 72h renewable_until
	if sessExp < now+guestSessionRenewTrigger && now < sessRenew {
		newExp := now + guestSessionWindowSec
		if newExp > sessRenew {
			newExp = sessRenew
		}
		go func(id string, exp int64) {
			c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = s.DB.WithWriteTx(c, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(c, `UPDATE guest_sessions SET expires_at = ? WHERE id = ?`, exp, id)
				return err
			})
		}(gc.SessionID, newExp)
	}
	return &gc, nil
}

func (s *Server) resolveGuestCapability(r *http.Request, opts resolveOpts) (*guestContext, *apiErr) {
	now := time.Now().Unix()

	// Priority 1: Explicit X-ShareFun-Guest-Session header (always authoritative for SPA/XHR/TUS)
	if hdr := strings.TrimSpace(r.Header.Get("X-ShareFun-Guest-Session")); hdr != "" {
		gc, aerr := s.lookupGuestSessionToken(r.Context(), hdr, opts.ExpectedSpaceID)
		if aerr != nil {
			return nil, aerr
		}
		if gc != nil {
			if opts.StrictRole != "" && gc.Role != opts.StrictRole {
				return nil, &apiErr{http.StatusForbidden, "FORBIDDEN_ROLE", "当前会话角色与请求不匹配"}
			}
			return gc, nil
		}
	}

	// Priority 2: Role-scoped cookies in deterministic preference order (fixes multi-role Relay cookie overwrite!)
	var cookieOrder []string
	if opts.StrictRole != "" {
		cookieOrder = []string{guestCookieNameForRole(opts.StrictRole), guestCookieLegacy}
	} else if len(opts.PreferredRoles) > 0 {
		for _, role := range opts.PreferredRoles {
			cookieOrder = append(cookieOrder, guestCookieNameForRole(role))
		}
		for _, fallback := range []string{guestCookieRoom, guestCookieDownload, guestCookieUpload, guestCookieLegacy} {
			exists := false
			for _, c := range cookieOrder {
				if c == fallback {
					exists = true
					break
				}
			}
			if !exists {
				cookieOrder = append(cookieOrder, fallback)
			}
		}
	} else {
		cookieOrder = []string{guestCookieRoom, guestCookieDownload, guestCookieUpload, guestCookieLegacy}
	}

	var firstErr *apiErr
	for _, cname := range cookieOrder {
		c, err := r.Cookie(cname)
		if err != nil || c.Value == "" {
			continue
		}
		gc, aerr := s.lookupGuestSessionToken(r.Context(), c.Value, opts.ExpectedSpaceID)
		if gc != nil {
			if opts.StrictRole != "" && gc.Role != opts.StrictRole {
				continue
			}
			return gc, nil
		}
		if aerr != nil && firstErr == nil {
			firstErr = aerr
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}

	// Priority 3: Direct Bearer capability token (for CLI / API callers on non-passcode links)
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		rawTok := strings.TrimSpace(authz[7:])
		if rawTok != "" {
			th := crypto.HashToken(rawTok)
			var gc guestContext
			var bidir, oneTime int
			var receivePolicy, ownerStatus string
			var revAt, pausedAt, expiresAt, trashedAt, batchClosedAt, ownerExpiresAt sql.NullInt64
			var passHash sql.NullString
			err := s.DB.Read.QueryRowContext(r.Context(), `
				SELECT t.id, t.space_id, s.owner_id, a.status, a.expires_at, t.role, t.revoked_at, t.paused_at,
				       s.mode, s.bidirectional, s.receive_policy, s.status, s.intake_state,
				       s.expires_at, s.trashed_at, s.one_time_consumed, s.batch_closed_at, s.passcode_hash, s.max_downloads
				FROM space_tokens t
				JOIN spaces s ON s.id = t.space_id
				JOIN admins a ON a.id = s.owner_id
				WHERE t.token_hash = ?`, th).Scan(
				&gc.TokenID, &gc.SpaceID, &gc.OwnerID, &ownerStatus, &ownerExpiresAt, &gc.Role, &revAt, &pausedAt,
				&gc.Mode, &bidir, &receivePolicy, &gc.SpaceStatus, &gc.IntakeState,
				&expiresAt, &trashedAt, &oneTime, &batchClosedAt, &passHash, &gc.MaxDownloads)
			if err != nil {
				return nil, &apiErr{http.StatusUnauthorized, "INVALID_TOKEN", "授权令牌无效"}
			}
			if opts.ExpectedSpaceID != "" && gc.SpaceID != opts.ExpectedSpaceID {
				return nil, &apiErr{http.StatusForbidden, "FORBIDDEN_SPACE", "无权访问此空间"}
			}
			if ownerStatus == "suspended" {
				return nil, &apiErr{http.StatusGone, "OWNER_SUSPENDED", "分享者账号已停用，此链接暂时不可用"}
			}
			if ownerExpiresAt.Valid && ownerExpiresAt.Int64 <= now {
				s.enforceUserExpired(r.Context(), gc.OwnerID)
				return nil, &apiErr{http.StatusGone, "OWNER_EXPIRED", "分享者账号已过期，此链接不再可用"}
			}
			if ownerStatus != "active" || revAt.Valid || gc.SpaceStatus == "revoked" || trashedAt.Valid {
				return nil, &apiErr{http.StatusGone, "LINK_REVOKED", "此链接已被关闭"}
			}
			if gc.SpaceStatus == "expired" || (expiresAt.Valid && expiresAt.Int64 <= now) {
				return nil, &apiErr{http.StatusGone, "LINK_EXPIRED", "此链接已过期"}
			}
			if passHash.Valid && passHash.String != "" {
				return nil, &apiErr{http.StatusUnauthorized, "PASSCODE_REQUIRED", "请先输入提取码解锁"}
			}
			if gc.Mode == "receive" && receivePolicy == "one_time" && (oneTime == 1 || batchClosedAt.Valid) && gc.Role == "upload" {
				return nil, &apiErr{http.StatusGone, "ONE_TIME_CONSUMED", "此一次性链接已完成使用"}
			}
			gc.Bidirect = bidir == 1
			gc.TokenPaused = pausedAt.Valid
			if cid := strings.TrimSpace(r.Header.Get("X-ShareFun-Client-ID")); cid != "" {
				gc.SessionID = "cli:" + crypto.HashToken(gc.TokenID + ":" + cid)[:24]
			} else {
				gc.SessionID = "cli:" + crypto.HashToken(gc.TokenID + ":" + ratelimit.ExtractClientIP(r, s.Cfg))[:24]
			}
			return &gc, nil
		}
	}

	return nil, &apiErr{http.StatusUnauthorized, "UNAUTHORIZED", "需要有效的访问授权"}
}

func (s *Server) loadGuestMetaByContext(ctx context.Context, gc *guestContext) (map[string]any, error) {
	var ownerID, mode, receivePolicy, title, note, status, intakeState string
	var bidir, oneTime int
	var expiresAt, batchClosedAt sql.NullInt64
	var claimedBy sql.NullString
	var maxTotalBytes, maxFileBytes, maxFiles, maxDownloads, usedBytes, reservedBytes, ownerQuota, ownerMaxFile int64
	if err := s.DB.Read.QueryRowContext(ctx, `
		SELECT s.owner_id, a.quota_bytes, a.max_file_bytes,
		       s.mode, s.bidirectional, s.receive_policy, s.title, s.note, s.status, s.intake_state, s.expires_at,
		       s.one_time_consumed, s.claimed_by_session_id, s.batch_closed_at,
		       s.max_total_bytes, s.max_file_bytes, s.max_files, s.max_downloads, s.used_bytes, s.reserved_bytes
		FROM spaces s
		JOIN admins a ON a.id = s.owner_id
		WHERE s.id = ? AND s.trashed_at IS NULL`, gc.SpaceID).Scan(
		&ownerID, &ownerQuota, &ownerMaxFile,
		&mode, &bidir, &receivePolicy, &title, &note, &status, &intakeState, &expiresAt,
		&oneTime, &claimedBy, &batchClosedAt,
		&maxTotalBytes, &maxFileBytes, &maxFiles, &maxDownloads, &usedBytes, &reservedBytes); err != nil {
		return nil, err
	}
	return s.buildGuestMetaDTO(ctx, ownerID, ownerQuota, ownerMaxFile, gc.SpaceID, gc.SessionID, gc.Role, mode, bidir == 1, gc.TokenPaused, receivePolicy, title, note, status, intakeState, expiresAt, claimedBy, batchClosedAt, oneTime == 1, maxTotalBytes, maxFileBytes, maxFiles, maxDownloads, usedBytes, reservedBytes), nil
}

func (s *Server) handleGuestMeta(w http.ResponseWriter, r *http.Request) {
	spaceID := r.PathValue("spaceID")
	roleHint := strings.TrimSpace(r.URL.Query().Get("role"))
	opts := resolveOpts{ExpectedSpaceID: spaceID}
	if roleHint == "download" || roleHint == "upload" || roleHint == "both" {
		opts.StrictRole = roleHint
	}
	gc, err := s.resolveGuestCapability(r, opts)
	if err != nil {
		writeError(w, err.status, err.code, err.msg)
		return
	}
	meta, qerr := s.loadGuestMetaByContext(r.Context(), gc)
	if qerr != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "空间不存在")
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) handleGuestListFiles(w http.ResponseWriter, r *http.Request) {
	spaceID := r.PathValue("spaceID")
	gc, err := s.resolveGuestCapability(r, resolveOpts{
		ExpectedSpaceID: spaceID,
		PreferredRoles:  []string{"download", "both"},
	})
	if err != nil {
		writeError(w, err.status, err.code, err.msg)
		return
	}
	// STRICT BLIND DROPBOX GUARD: upload-only roles NEVER list space files!
	if gc.Role != "download" && gc.Role != "both" {
		writeError(w, http.StatusForbidden, "FORBIDDEN_ROLE", "上传链接无权查看已有文件列表")
		return
	}
	if gc.TokenPaused || gc.SpaceStatus == "paused" {
		writeError(w, http.StatusLocked, "TOKEN_PAUSED", "此下载链接已暂停")
		return
	}
	files, qerr := s.guestDownloadList(r, gc)
	if qerr != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取文件，请稍后重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func (s *Server) handleGuestMyUploads(w http.ResponseWriter, r *http.Request) {
	spaceID := r.PathValue("spaceID")
	gc, err := s.resolveGuestCapability(r, resolveOpts{
		ExpectedSpaceID: spaceID,
		PreferredRoles:  []string{"upload", "both"},
	})
	if err != nil {
		writeError(w, err.status, err.code, err.msg)
		return
	}
	if gc.Role != "upload" && gc.Role != "both" {
		writeError(w, http.StatusForbidden, "FORBIDDEN_ROLE", "无上传权限")
		return
	}
	files, qerr := s.listSpaceFiles(r.Context(), spaceID, true, gc.SessionID)
	if qerr != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取文件，请稍后重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func (s *Server) handleGuestAbortUpload(w http.ResponseWriter, r *http.Request) {
	spaceID := r.PathValue("spaceID")
	uploadID := r.PathValue("uploadID")
	gc, err := s.resolveGuestCapability(r, resolveOpts{
		ExpectedSpaceID: spaceID,
		PreferredRoles:  []string{"upload", "both"},
	})
	if err != nil {
		writeError(w, err.status, err.code, err.msg)
		return
	}
	if gc.Role != "upload" && gc.Role != "both" {
		writeError(w, http.StatusForbidden, "FORBIDDEN_ROLE", "无权操作")
		return
	}
	var fileID, ownerSess string
	if qerr := s.DB.Read.QueryRowContext(r.Context(), `
		SELECT file_id, uploader_session_id FROM upload_sessions WHERE upload_id = ? AND space_id = ?`,
		uploadID, spaceID).Scan(&fileID, &ownerSess); qerr != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "未找到进行中的上传任务")
		return
	}
	if ownerSess != gc.SessionID {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "只能取消自己发起的上传")
		return
	}
	if qerr := s.deleteFileInternal(r.Context(), spaceID, fileID, true); qerr != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "取消传输失败，请重试")
		return
	}
	s.untrackTransfer(uploadID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGuestDeleteFile(w http.ResponseWriter, r *http.Request) {
	spaceID := r.PathValue("spaceID")
	fileID := r.PathValue("fileID")
	gc, err := s.resolveGuestCapability(r, resolveOpts{
		ExpectedSpaceID: spaceID,
		PreferredRoles:  []string{"both"},
	})
	if err != nil {
		writeError(w, err.status, err.code, err.msg)
		return
	}
	// Only Bidirectional Room uploaders can delete their own committed session files
	if gc.Role != "both" || !gc.Bidirect {
		writeError(w, http.StatusForbidden, "FORBIDDEN_ROLE", "无权删除文件")
		return
	}
	var ownerSess string
	if qerr := s.DB.Read.QueryRowContext(r.Context(), `
		SELECT uploader_session_id FROM files WHERE file_id = ? AND space_id = ? AND state = 'ready' AND deleted_at IS NULL AND trashed_at IS NULL`,
		fileID, spaceID).Scan(&ownerSess); qerr != nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "文件不存在")
		return
	}
	if ownerSess != gc.SessionID {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "只能删除本会话上传的文件")
		return
	}
	if err := s.deleteFileInternal(r.Context(), spaceID, fileID, false); err != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "移除文件失败，请重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGuestUpdateNote(w http.ResponseWriter, r *http.Request) {
	spaceID := r.PathValue("spaceID")
	gc, err := s.resolveGuestCapability(r, resolveOpts{
		ExpectedSpaceID: spaceID,
		PreferredRoles:  []string{"upload", "both"},
	})
	if err != nil {
		writeError(w, err.status, err.code, err.msg)
		return
	}
	if gc.Role != "upload" && gc.Role != "both" {
		writeError(w, http.StatusForbidden, "FORBIDDEN_ROLE", "仅上传方可以附带留言")
		return
	}
	var req struct {
		UploaderName string `json:"uploader_name"`
		UploaderNote string `json:"uploader_note"`
	}
	if derr := decodeJSON(r, &req, 16*1024); derr != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "请求格式无效")
		return
	}
	// Rune-safe UTF-8 cleaning (never slices multi-byte Chinese characters in half!)
	name := sanitize.CleanUTF8Field(req.UploaderName, 80, false)
	note := sanitize.CleanUTF8Field(req.UploaderNote, 500, true)

	now := time.Now().Unix()
	_ = s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		_, _ = tx.ExecContext(r.Context(), `
			UPDATE files SET uploader_name = ?, uploader_note = ?, updated_at = ?
			WHERE space_id = ? AND uploader_session_id = ? AND deleted_at IS NULL`, name, note, now, spaceID, gc.SessionID)
		_, _ = tx.ExecContext(r.Context(), `UPDATE guest_sessions SET label = ?, note = ? WHERE id = ?`, name, note, gc.SessionID)
		return nil
	})
	s.Hub.PublishSpace(gc.OwnerID, spaceID, sse.Event{
		Type: "note_updated",
		Data: map[string]any{
			"space_id":      spaceID,
			"uploader_name": name,
			"uploader_note": note,
		},
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"uploader_name": name,
		"uploader_note": note,
	})
}

// handleGuestCompleteBatch atomically closes a Mode B one_time receive batch only after the claimer's uploads finish.
func (s *Server) handleGuestCompleteBatch(w http.ResponseWriter, r *http.Request) {
	spaceID := r.PathValue("spaceID")
	gc, err := s.resolveGuestCapability(r, resolveOpts{
		ExpectedSpaceID: spaceID,
		PreferredRoles:  []string{"upload"},
	})
	if err != nil {
		writeError(w, err.status, err.code, err.msg)
		return
	}
	if gc.Role != "upload" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	now := time.Now().Unix()
	var cerr *apiErr
	txErr := s.DB.WithWriteTx(r.Context(), func(tx *sql.Tx) error {
		var mode, policy string
		var oneTime int
		var claimedBy sql.NullString
		var batchClosed sql.NullInt64
		if qerr := tx.QueryRowContext(r.Context(), `
			SELECT mode, receive_policy, one_time_consumed, claimed_by_session_id, batch_closed_at
			FROM spaces WHERE id = ?`, spaceID).Scan(&mode, &policy, &oneTime, &claimedBy, &batchClosed); qerr != nil {
			cerr = &apiErr{http.StatusNotFound, "NOT_FOUND", "收件空间不存在"}
			return nil
		}
		if mode != "receive" || policy != "one_time" {
			return nil
		}
		if oneTime == 1 || batchClosed.Valid {
			if claimedBy.Valid && claimedBy.String == gc.SessionID {
				return nil // Idempotent repeat call by same claimer
			}
			cerr = &apiErr{http.StatusGone, "ONE_TIME_CONSUMED", "此一次性收件链接已结束"}
			return nil
		}
		if claimedBy.Valid && claimedBy.String != "" && claimedBy.String != gc.SessionID {
			cerr = &apiErr{http.StatusConflict, "ERR_ONE_TIME_CLAIMED", "该一次性收件链接正在由其他上传方使用"}
			return nil
		}

		// A reopened batch must start with a fresh reservation. Files from a
		// previous batch can still belong to the same browser session.
		if !claimedBy.Valid || claimedBy.String == "" {
			cerr = &apiErr{http.StatusBadRequest, "BATCH_EMPTY", "请先上传至少一个文件"}
			return nil
		}
		var inFlight, readyCount int
		if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM upload_sessions WHERE space_id = ? AND uploader_session_id = ?`, spaceID, gc.SessionID).Scan(&inFlight); err != nil {
			return err
		}
		if inFlight > 0 {
			cerr = &apiErr{http.StatusConflict, "BATCH_UPLOADS_IN_PROGRESS", "仍有文件正在上传中，请等全部传完后再结束投递"}
			return nil
		}
		if err := tx.QueryRowContext(r.Context(), `
			SELECT COUNT(*) FROM files
			WHERE space_id = ? AND uploader_session_id = ? AND state = 'ready' AND deleted_at IS NULL AND trashed_at IS NULL`,
			spaceID, gc.SessionID).Scan(&readyCount); err != nil {
			return err
		}
		if readyCount == 0 {
			cerr = &apiErr{http.StatusBadRequest, "BATCH_EMPTY", "请先上传至少一个文件"}
			return nil
		}

		_, err := tx.ExecContext(r.Context(), `
			UPDATE spaces
			SET one_time_consumed = 1, batch_closed_at = ?, intake_state = 'closed',
			    claimed_by_session_id = COALESCE(claimed_by_session_id, ?), claimed_at = COALESCE(claimed_at, ?), updated_at = ?
			WHERE id = ?`, now, gc.SessionID, now, now, spaceID)
		return err
	})
	if txErr != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "结束本批收件失败，请重试")
		return
	}
	if cerr != nil {
		writeError(w, cerr.status, cerr.code, cerr.msg)
		return
	}
	s.Hub.PublishSpace(gc.OwnerID, spaceID, sse.Event{Type: "batch_closed", Data: map[string]any{"space_id": spaceID}})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGuestEvents(w http.ResponseWriter, r *http.Request) {
	spaceID := r.PathValue("spaceID")
	roleHint := strings.TrimSpace(r.URL.Query().Get("role"))
	opts := resolveOpts{ExpectedSpaceID: spaceID}
	if roleHint == "download" || roleHint == "upload" || roleHint == "both" {
		opts.StrictRole = roleHint
	}
	gc, err := s.resolveGuestCapability(r, opts)
	if err != nil {
		writeError(w, err.status, err.code, err.msg)
		return
	}

	var files []FileDTO
	var qerr error
	var topics []string
	if gc.TokenPaused || gc.SpaceStatus == "paused" {
		files = []FileDTO{}
		topics = []string{"token:" + gc.TokenID, "space-lifecycle:" + spaceID, "owner-guests:" + gc.OwnerID}
	} else if gc.Role == "download" || gc.Role == "both" {
		files, qerr = s.guestDownloadList(r, gc)
		topics = []string{"space:" + spaceID, "token:" + gc.TokenID, "owner-guests:" + gc.OwnerID}
	} else {
		// Blind dropbox uploaders NEVER receive other uploaders' filenames, ONLY their own session + token/space lifecycle events
		files, qerr = s.listSpaceFiles(r.Context(), spaceID, true, gc.SessionID)
		topics = []string{"guest-session:" + gc.SessionID, "token:" + gc.TokenID, "space-lifecycle:" + spaceID, "owner-guests:" + gc.OwnerID}
	}
	if qerr != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取文件，请稍后重试")
		return
	}
	meta, qerr := s.loadGuestMetaByContext(r.Context(), gc)
	if qerr != nil {
		writeError(w, http.StatusInternalServerError, "DB_ERR", "无法读取传输信息，请重试")
		return
	}
	s.Hub.ServeHTTPTopics(w, r, topics, "guest:"+gc.SessionID, sse.Event{
		Type: "snapshot",
		Data: map[string]any{
			"space_id": spaceID,
			"role":     gc.Role,
			"meta":     meta,
			"files":    files,
		},
	})
}

// A visitor who used the last slot is still entitled to a resume. Only look
// up lease keys for files at the cap, in bounded batches. The actual request
// still rechecks availability in the writer transaction.
func (s *Server) guestDownloadList(r *http.Request, gc *guestContext) ([]FileDTO, error) {
	files, err := s.listSpaceFiles(r.Context(), gc.SpaceID, true, "")
	if err != nil || gc.MaxDownloads <= 0 {
		return files, err
	}
	const batch = 300
	for start := 0; start < len(files); start += batch {
		keys := map[string]int{}
		args := []any{gc.SpaceID, time.Now().Unix()}
		for i := start; i < min(start+batch, len(files)); i++ {
			f := &files[i]
			if f.State != "ready" || f.DownloadCount < gc.MaxDownloads {
				continue
			}
			f.DownloadExhausted = true
			k := s.computeLeaseKey(r, gc.SpaceID, f.FileID, gc.SessionID)
			keys[k] = i
			args = append(args, k)
		}
		if len(keys) == 0 {
			continue
		}
		stmt := `SELECT lease_key FROM download_leases
			WHERE space_id=? AND expires_at>? AND lease_key IN (?` + strings.Repeat(",?", len(keys)-1) + ")"
		rows, err := s.DB.Read.QueryContext(r.Context(), stmt, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				return nil, err
			}
			files[keys[k]].DownloadExhausted = false
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return files, nil
}
