package storage

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/tus/tusd/v2/pkg/handler"

	"sharefun/internal/crypto"
	"sharefun/internal/ratelimit"
	"sharefun/internal/sanitize"
)

type ctxKey string

const (
	CtxUploadAuthKey  ctxKey = "sharefun_upload_auth"
	CtxChunkSHA256Key ctxKey = "sharefun_chunk_sha256"
	CtxClientIPKey    ctxKey = "sharefun_client_ip"
)

type UploadAuth struct {
	ActorType         string // "user" | "guest"
	UserID            string // populated when ActorType == "user"
	UserRole          string // "owner" | "member"
	SpaceID           string
	TokenID           string
	UploaderSessionID string
	UploaderName      string
	UploaderNote      string
}

func (a UploadAuth) IsUser() bool {
	return a.ActorType == "user"
}

type CommitNotification struct {
	OwnerID           string `json:"owner_id,omitempty"`
	SpaceID           string `json:"space_id"`
	FileID            string `json:"file_id"`
	UploadID          string `json:"upload_id"`
	Name              string `json:"name"`
	RelPath           string `json:"rel_path"`
	Size              int64  `json:"size"`
	SHA256            string `json:"sha256"`
	UploaderSessionID string `json:"uploader_session_id"`
	UploaderName      string `json:"uploader_name"`
	CommittedAt       int64  `json:"committed_at"`
}

var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 256*1024)
		return &b
	},
}

// ShareFunStore implements tusd/v2 DataStore + TerminatableDataStore with:
// - single-transaction atomic global/space quota, disk watermark, and one_time claim reservation
// - Seek(offset) writes (zero O_APPEND duplication) + incremental sha256 & crc32 BinaryMarshaler
// - partial-write checkpoint persistence on disconnect/cancel
// - optional per-chunk X-Chunk-SHA256 verification (returns HTTP 460 on mismatch)
// - atomic fsync + same-mount rename + DB phase-3 commit on FinishUpload
type ShareFunStore struct {
	Mgr       *Manager
	Bandwidth *ratelimit.BandwidthManager
	OnCommit  func(CommitNotification)
	OnStart   func(ownerID, spaceID, fileID, uploadID, name, relPath string, size int64)
	OnAbort   func(uploadID string)

	// Test-only deterministic crash-window hook (ignored unless Mgr.Cfg.Env == "test").
	// If non-nil and returns an error, FinishUpload aborts right after rename(2) before Phase-3 DB commit.
	PostRenameBeforeDBCommit func(fileID, blobID string) error
}

func (s *ShareFunStore) UseIn(composer *handler.StoreComposer) {
	composer.UseCore(s)
	composer.UseTerminater(s)
}

func (s *ShareFunStore) NewUpload(ctx context.Context, info handler.FileInfo) (handler.Upload, error) {
	auth, ok := ctx.Value(CtxUploadAuthKey).(UploadAuth)
	if !ok || auth.SpaceID == "" {
		return nil, handler.NewError("ERR_UNAUTHORIZED", "upload authorization required", http.StatusForbidden)
	}
	if info.SizeIsDeferred {
		return nil, handler.NewError("ERR_SIZE_REQUIRED", "Upload-Length is required", http.StatusBadRequest)
	}
	if info.Size < 0 {
		return nil, handler.NewError("ERR_INVALID_SIZE", "invalid upload size", http.StatusBadRequest)
	}

	// Fail-closed disk headroom snapshot before entering serialized SQLite write transaction
	totalDisk, availDisk, safetyFloor, statErr := s.Mgr.statfsHeadroom()
	if statErr != nil {
		return nil, handler.NewError("STORAGE_STAT_ERR", "unable to verify server disk space", http.StatusInsufficientStorage)
	}

	globalMaxStorage, globalMaxFile, _ := s.Mgr.Limits()
	if globalMaxFile > 0 && info.Size > globalMaxFile {
		return nil, handler.NewError("FILE_TOO_LARGE", fmt.Sprintf("file exceeds maximum size of %d bytes", globalMaxFile), http.StatusRequestEntityTooLarge)
	}

	rawName := info.MetaData["filename"]
	rawRel := info.MetaData["relativePath"]
	if rawRel == "" {
		rawRel = info.MetaData["rel_path"]
	}
	relDir, cleanName := sanitize.SplitRelPathAndName(rawRel, rawName)
	mimeType := info.MetaData["filetype"]
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	rawUploaderName := auth.UploaderName
	if metaName := info.MetaData["uploaderName"]; metaName != "" && rawUploaderName == "" {
		rawUploaderName = metaName
	}
	rawUploaderNote := auth.UploaderNote
	if metaNote := info.MetaData["uploaderNote"]; metaNote != "" && rawUploaderNote == "" {
		rawUploaderNote = metaNote
	}
	uploaderName := sanitize.CleanUTF8Field(rawUploaderName, 80, false)
	uploaderNote := sanitize.CleanUTF8Field(rawUploaderNote, 500, true)

	uploadID := crypto.NewID() // 128-bit CSPRNG (non-predictable)
	fileID := crypto.NewID()
	blobID := crypto.NewID()
	storageKey := BlobStorageKey(blobID)
	stagingFilename := uploadID + ".part"

	initSHA, err := sha256.New().(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return nil, err
	}
	initCRC, err := crc32.NewIEEE().(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return nil, err
	}

	now := time.Now().Unix()
	sessionExpires := time.Now().Add(s.Mgr.Cfg.StagingTTL).Unix()
	metaJSON, _ := json.Marshal(info.MetaData)

	var finalDisplayName string
	var spaceOwnerID string
	err = s.Mgr.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		// 1. Validate space, workspace ownership, and owner account status inside single BEGIN IMMEDIATE tx
		var ownerID, ownerStatus string
		var ownerExpiresAt sql.NullInt64
		var ownerQuotaBytes, ownerMaxFileBytes int64
		var status, intakeState, mode, receivePolicy string
		var expiresAt, trashedAt, batchClosedAt sql.NullInt64
		var claimedBy sql.NullString
		var maxTotal, maxFile, maxFiles, usedBytes, reservedBytes, fileCount int64
		var oneTimeConsumed int
		err := tx.QueryRowContext(ctx, `
			SELECT s.owner_id, a.status, a.expires_at, a.quota_bytes, a.max_file_bytes,
			       s.status, s.intake_state, s.mode, s.receive_policy, s.expires_at, s.trashed_at,
			       s.max_total_bytes, s.max_file_bytes, s.max_files, s.used_bytes, s.reserved_bytes, s.file_count,
			       s.one_time_consumed, s.claimed_by_session_id, s.batch_closed_at
			FROM spaces s
			JOIN admins a ON a.id = s.owner_id
			WHERE s.id = ?`, auth.SpaceID).Scan(
			&ownerID, &ownerStatus, &ownerExpiresAt, &ownerQuotaBytes, &ownerMaxFileBytes,
			&status, &intakeState, &mode, &receivePolicy, &expiresAt, &trashedAt,
			&maxTotal, &maxFile, &maxFiles, &usedBytes, &reservedBytes, &fileCount,
			&oneTimeConsumed, &claimedBy, &batchClosedAt)
		if err != nil {
			return handler.NewError("ERR_NOT_FOUND", "space not found", http.StatusNotFound)
		}
		spaceOwnerID = ownerID

		// Strict workspace isolation: authenticated user can ONLY upload into spaces they own (uniform 404 otherwise)
		if auth.IsUser() && ownerID != auth.UserID {
			return handler.NewError("ERR_NOT_FOUND", "space not found", http.StatusNotFound)
		}

		// Owner account status & expiration enforcement
		if ownerStatus == "suspended" {
			if auth.IsUser() {
				return handler.NewError("USER_SUSPENDED", "account is suspended", http.StatusForbidden)
			}
			return handler.NewError("OWNER_SUSPENDED", "this link is no longer available", http.StatusGone)
		}
		if ownerExpiresAt.Valid && ownerExpiresAt.Int64 <= now {
			if auth.IsUser() {
				return handler.NewError("USER_EXPIRED", "account has expired", http.StatusForbidden)
			}
			return handler.NewError("OWNER_EXPIRED", "this link is no longer available", http.StatusGone)
		}
		if ownerStatus != "active" {
			return handler.NewError("ERR_UNAUTHORIZED", "account is not active", http.StatusForbidden)
		}

		// 2. Validate space state, intake_state, expiry, trash, and per-token revocation/pause
		if trashedAt.Valid || status == "revoked" {
			return handler.NewError("ERR_SPACE_CLOSED", "this link has been closed", http.StatusGone)
		}
		if status == "expired" || (expiresAt.Valid && expiresAt.Int64 <= now) {
			return handler.NewError("ERR_EXPIRED", "this link has expired", http.StatusGone)
		}
		if status == "paused" || intakeState == "paused" {
			return handler.NewError("ERR_SPACE_PAUSED", "uploads are currently paused for this link", http.StatusLocked)
		}
		if intakeState == "closed" || status != "active" {
			return handler.NewError("ERR_SPACE_CLOSED", "this link is not currently accepting uploads", http.StatusGone)
		}

		if !auth.IsUser() && auth.TokenID != "" {
			var tokRev, tokPaused sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT revoked_at, paused_at FROM space_tokens WHERE id = ? AND space_id = ?`, auth.TokenID, auth.SpaceID).Scan(&tokRev, &tokPaused); err != nil {
				return handler.NewError("ERR_UNAUTHORIZED", "upload token invalid", http.StatusForbidden)
			}
			if tokRev.Valid {
				return handler.NewError("LINK_REVOKED", "this upload link has been revoked", http.StatusGone)
			}
			if tokPaused.Valid {
				return handler.NewError("TOKEN_PAUSED", "this upload link is currently paused", http.StatusLocked)
			}
		}

		// 3. Strictest single-file limit across global, owner, and space
		effectiveMaxFile := StrictestPositive(globalMaxFile, ownerMaxFileBytes, maxFile)
		if effectiveMaxFile > 0 && info.Size > effectiveMaxFile {
			return handler.NewError("FILE_TOO_LARGE", "file exceeds maximum allowed size", http.StatusRequestEntityTooLarge)
		}

		// 4. Atomic per-user logical storage quota (live + trashed ready files + in-flight reserved <= owner.quota_bytes)
		if ownerQuotaBytes >= 0 {
			var ownerLogicalUsed, ownerReserved int64
			if err := tx.QueryRowContext(ctx, `
				SELECT COALESCE(SUM(f.actual_bytes), 0)
				FROM files f
				JOIN spaces s ON s.id = f.space_id
				WHERE s.owner_id = ? AND f.state = 'ready' AND f.deleted_at IS NULL`, ownerID).Scan(&ownerLogicalUsed); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `
				SELECT COALESCE(SUM(u.reserved_bytes), 0)
				FROM upload_sessions u
				JOIN spaces s ON s.id = u.space_id
				WHERE s.owner_id = ?`, ownerID).Scan(&ownerReserved); err != nil {
				return err
			}
			if !FitsQuotaLimit(ownerLogicalUsed, ownerReserved, info.Size, ownerQuotaBytes) {
				return handler.NewError("QUOTA_EXCEEDED_USER", "user storage quota exceeded", http.StatusInsufficientStorage)
			}
		}

		// 5. Atomic global storage & physical disk headroom checks inside serialized BEGIN IMMEDIATE txn
		var physicalUsed, totalReserved, unwritten int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(size_bytes), 0) FROM blobs WHERE state IN ('ready', 'verifying')`).Scan(&physicalUsed); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(reserved_bytes), 0), COALESCE(SUM(MAX(0, reserved_bytes - received_bytes)), 0) FROM upload_sessions`).Scan(&totalReserved, &unwritten); err != nil {
			return err
		}
		if globalMaxStorage > 0 && !fitsTwoTermLimit(physicalUsed, totalReserved, info.Size, globalMaxStorage) {
			return handler.NewError("STORAGE_QUOTA_FULL", "global storage quota reached", http.StatusInsufficientStorage)
		}
		if totalDisk > 0 && !fitsDiskHeadroom(availDisk, unwritten, info.Size, safetyFloor) {
			return handler.NewError("STORAGE_LOW_WATERMARK", "server storage space is full", http.StatusInsufficientStorage)
		}

		// 6. Space-scoped limits (overflow-safe)
		if maxFiles > 0 && fileCount >= maxFiles {
			return handler.NewError("MAX_FILES_EXCEEDED", "file count limit reached", http.StatusUnprocessableEntity)
		}
		if maxTotal > 0 && !fitsTwoTermLimit(usedBytes, reservedBytes, info.Size, maxTotal) {
			return handler.NewError("QUOTA_EXCEEDED", "space storage quota exceeded", http.StatusRequestEntityTooLarge)
		}

		// 7. Atomic single-batch claim for Mode B one_time receive links (ShareFUN 1.0 P0.4)
		if mode == "receive" && receivePolicy == "one_time" && !auth.IsUser() {
			if oneTimeConsumed == 1 || batchClosedAt.Valid {
				return handler.NewError("ERR_ONE_TIME_USED", "this one-time link has already been used", http.StatusGone)
			}
			if !claimedBy.Valid || claimedBy.String == "" {
				res, err := tx.ExecContext(ctx, `
					UPDATE spaces
					SET claimed_by_session_id = ?, claimed_at = ?, updated_at = ?
					WHERE id = ? AND claimed_by_session_id IS NULL AND one_time_consumed = 0 AND batch_closed_at IS NULL`,
					auth.UploaderSessionID, now, now, auth.SpaceID)
				if err != nil {
					return err
				}
				if n, _ := res.RowsAffected(); n == 0 {
					return handler.NewError("ERR_ONE_TIME_CLAIMED", "this one-time link is already in use by another sender", http.StatusConflict)
				}
			} else if claimedBy.String != auth.UploaderSessionID {
				return handler.NewError("ERR_ONE_TIME_CLAIMED", "this one-time link is already in use by another sender", http.StatusConflict)
			}
		}

		// 8. Fallback to guest session's saved label/note if omitted from Upload-Metadata
		if !auth.IsUser() && auth.UploaderSessionID != "" && (uploaderName == "" || uploaderNote == "") {
			var sessLabel, sessNote string
			if tx.QueryRowContext(ctx, `SELECT label, note FROM guest_sessions WHERE id = ?`, auth.UploaderSessionID).Scan(&sessLabel, &sessNote) == nil {
				if uploaderName == "" && sessLabel != "" {
					uploaderName = sanitize.CleanUTF8Field(sessLabel, 80, false)
				}
				if uploaderNote == "" && sessNote != "" {
					uploaderNote = sanitize.CleanUTF8Field(sessNote, 500, true)
				}
			}
		}

		// 9. Atomic same-filename disambiguation inside BEGIN IMMEDIATE txn
		finalDisplayName = cleanName
		canon := sanitize.CanonicalKey(relDir, finalDisplayName)
		for n := 1; n <= 1000; n++ {
			var exists int
			_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM files WHERE space_id = ? AND canonical_key = ? AND deleted_at IS NULL AND trashed_at IS NULL AND state IN ('uploading', 'verifying', 'ready')`, auth.SpaceID, canon).Scan(&exists)
			if exists == 0 {
				break
			}
			finalDisplayName = sanitize.DisambiguateName(cleanName, n)
			canon = sanitize.CanonicalKey(relDir, finalDisplayName)
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO blobs (blob_id, storage_key, size_bytes, sha256, crc32, state, ref_count, created_at)
			VALUES (?, ?, 0, '', 0, 'staged', 1, ?)`, blobID, storageKey, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO files (file_id, space_id, blob_id, original_name, rel_path, canonical_key, mime_type, declared_size, actual_bytes, state, uploader_session_id, uploader_name, uploader_note, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 'uploading', ?, ?, ?, ?, ?)`,
			fileID, auth.SpaceID, blobID, finalDisplayName, relDir, canon, mimeType, info.Size, auth.UploaderSessionID, uploaderName, uploaderNote, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO upload_sessions (upload_id, file_id, blob_id, space_id, token_id, uploader_session_id, staging_filename, declared_size, reserved_bytes, received_bytes, sha256_state, crc32_state, metadata_json, expires_at, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?)`,
			uploadID, fileID, blobID, auth.SpaceID, auth.TokenID, auth.UploaderSessionID, stagingFilename, info.Size, info.Size, initSHA, initCRC, string(metaJSON), sessionExpires, now, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spaces SET reserved_bytes = reserved_bytes + ?, file_count = file_count + 1, updated_at = ? WHERE id = ?`, info.Size, now, auth.SpaceID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Create staging file after DB commit (rollback DB on failure)
	stagingPath := s.Mgr.StagingPath(stagingFilename)
	f, err := os.OpenFile(stagingPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		_ = s.Mgr.markUploadFailedDB(ctx, uploadID, fileID, blobID, auth.SpaceID, auth.UploaderSessionID, info.Size)
		return nil, err
	}
	_ = f.Close()

	if s.OnStart != nil {
		s.OnStart(spaceOwnerID, auth.SpaceID, fileID, uploadID, finalDisplayName, relDir, info.Size)
	}

	return &shareFunUpload{
		store:             s,
		ownerID:           spaceOwnerID,
		uploadID:          uploadID,
		fileID:            fileID,
		blobID:            blobID,
		spaceID:           auth.SpaceID,
		tokenID:           auth.TokenID,
		uploaderSessionID: auth.UploaderSessionID,
		storageKey:        storageKey,
		stagingFilename:   stagingFilename,
		displayName:       finalDisplayName,
		relPath:           relDir,
		uploaderName:      uploaderName,
		declaredSize:      info.Size,
		reservedBytes:     info.Size,
		receivedBytes:     0,
		meta:              info.MetaData,
	}, nil
}

func (s *ShareFunStore) GetUpload(ctx context.Context, id string) (handler.Upload, error) {
	var u shareFunUpload
	var metaJSON, ownerStatus string
	var ownerExpiresAt sql.NullInt64
	err := s.Mgr.DB.Read.QueryRowContext(ctx, `
		SELECT s.owner_id, a.status, a.expires_at,
		       u.upload_id, u.file_id, u.blob_id, u.space_id, u.token_id, u.uploader_session_id,
		       b.storage_key, u.staging_filename, f.original_name, f.rel_path, f.uploader_name,
		       u.declared_size, u.reserved_bytes, u.received_bytes, u.metadata_json
		FROM upload_sessions u
		JOIN files f ON f.file_id = u.file_id
		JOIN blobs b ON b.blob_id = u.blob_id
		JOIN spaces s ON s.id = u.space_id
		JOIN admins a ON a.id = s.owner_id
		WHERE u.upload_id = ?`, id).Scan(
		&u.ownerID, &ownerStatus, &ownerExpiresAt,
		&u.uploadID, &u.fileID, &u.blobID, &u.spaceID, &u.tokenID, &u.uploaderSessionID,
		&u.storageKey, &u.stagingFilename, &u.displayName, &u.relPath, &u.uploaderName,
		&u.declaredSize, &u.reservedBytes, &u.receivedBytes, &metaJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, handler.ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	now := time.Now().Unix()
	// Enforce strict cross-workspace & cross-uploader isolation on HEAD/PATCH/DELETE
	if auth, ok := ctx.Value(CtxUploadAuthKey).(UploadAuth); ok {
		if auth.IsUser() {
			if u.ownerID != auth.UserID {
				return nil, handler.ErrNotFound
			}
			if ownerStatus == "suspended" {
				return nil, handler.NewError("USER_SUSPENDED", "account is suspended", http.StatusForbidden)
			}
			if ownerExpiresAt.Valid && ownerExpiresAt.Int64 <= now {
				return nil, handler.NewError("USER_EXPIRED", "account has expired", http.StatusForbidden)
			}
		} else {
			if auth.SpaceID != u.spaceID {
				return nil, handler.NewError("ERR_FORBIDDEN", "forbidden", http.StatusForbidden)
			}
			if u.uploaderSessionID != "" && auth.UploaderSessionID != u.uploaderSessionID {
				return nil, handler.NewError("ERR_FORBIDDEN", "cannot access another uploader's session", http.StatusForbidden)
			}
			if ownerStatus != "active" || (ownerExpiresAt.Valid && ownerExpiresAt.Int64 <= now) {
				return nil, handler.NewError("OWNER_SUSPENDED", "this link is no longer available", http.StatusGone)
			}
		}
	}

	u.store = s
	u.meta = make(handler.MetaData)
	_ = json.Unmarshal([]byte(metaJSON), &u.meta)
	return &u, nil
}

func (s *ShareFunStore) AsTerminatableUpload(upload handler.Upload) handler.TerminatableUpload {
	return upload.(*shareFunUpload)
}

type shareFunUpload struct {
	store             *ShareFunStore
	ownerID           string
	uploadID          string
	fileID            string
	blobID            string
	spaceID           string
	tokenID           string
	uploaderSessionID string
	storageKey        string
	stagingFilename   string
	displayName       string
	relPath           string
	uploaderName      string
	declaredSize      int64
	reservedBytes     int64
	receivedBytes     int64
	meta              handler.MetaData
}

func (u *shareFunUpload) GetInfo(ctx context.Context) (handler.FileInfo, error) {
	return handler.FileInfo{
		ID:       u.uploadID,
		Size:     u.declaredSize,
		Offset:   u.receivedBytes,
		MetaData: u.meta,
		Storage: map[string]string{
			"file_id":  u.fileID,
			"space_id": u.spaceID,
			"owner_id": u.ownerID,
		},
	}, nil
}

func (u *shareFunUpload) WriteChunk(ctx context.Context, offset int64, src io.Reader) (int64, error) {
	// Fetch authoritative offset, hash state, space status, owner status, and token revocation/pause from SQLite
	var dbOffset int64
	var shaState, crcState []byte
	var spaceStatus, intakeState, tokenID, ownerStatus string
	var spaceExpires, spaceTrashed, ownerExpiresAt sql.NullInt64
	err := u.store.Mgr.DB.Read.QueryRowContext(ctx, `
		SELECT u.received_bytes, u.sha256_state, u.crc32_state, u.token_id,
		       s.status, s.intake_state, s.expires_at, s.trashed_at,
		       a.status, a.expires_at
		FROM upload_sessions u
		JOIN spaces s ON s.id = u.space_id
		JOIN admins a ON a.id = s.owner_id
		WHERE u.upload_id = ?`, u.uploadID).Scan(&dbOffset, &shaState, &crcState, &tokenID, &spaceStatus, &intakeState, &spaceExpires, &spaceTrashed, &ownerStatus, &ownerExpiresAt)
	if err != nil {
		return 0, handler.ErrNotFound
	}
	now := time.Now().Unix()
	if ownerStatus != "active" || (ownerExpiresAt.Valid && ownerExpiresAt.Int64 <= now) {
		return 0, handler.NewError("ERR_SPACE_REVOKED", "account is suspended or expired", http.StatusGone)
	}
	if spaceTrashed.Valid || spaceStatus == "revoked" || spaceStatus == "expired" || intakeState == "closed" || (spaceExpires.Valid && spaceExpires.Int64 <= now) {
		return 0, handler.NewError("ERR_SPACE_REVOKED", "link has expired or been closed", http.StatusGone)
	}
	if spaceStatus == "paused" || intakeState == "paused" {
		return 0, handler.NewError("ERR_SPACE_PAUSED", "uploads are currently paused", http.StatusLocked)
	}
	if tokenID != "" {
		var tokRev, tokPaused sql.NullInt64
		if qerr := u.store.Mgr.DB.Read.QueryRowContext(ctx, `SELECT revoked_at, paused_at FROM space_tokens WHERE id = ?`, tokenID).Scan(&tokRev, &tokPaused); qerr == nil {
			if tokRev.Valid {
				return 0, handler.NewError("LINK_REVOKED", "upload link has been revoked", http.StatusGone)
			}
			if tokPaused.Valid {
				return 0, handler.NewError("TOKEN_PAUSED", "upload link is paused", http.StatusLocked)
			}
		}
	}
	if offset != dbOffset {
		return 0, handler.NewError("ERR_OFFSET_MISMATCH", "upload offset mismatch", http.StatusConflict)
	}

	sh := sha256.New()
	cr := crc32.NewIEEE()
	if err := sh.(encoding.BinaryUnmarshaler).UnmarshalBinary(shaState); err != nil {
		return 0, err
	}
	if err := cr.(encoding.BinaryUnmarshaler).UnmarshalBinary(crcState); err != nil {
		return 0, err
	}

	stagingPath := u.store.Mgr.StagingPath(u.stagingFilename)
	f, err := os.OpenFile(stagingPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	// Align staging file strictly to authoritative SQLite offset (eliminates any uncommitted tail bytes after SIGKILL/disconnect)
	if st, statErr := f.Stat(); statErr == nil && st.Size() != offset {
		if err := f.Truncate(offset); err != nil {
			return 0, err
		}
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return 0, err
	}

	// Hard write-clamp: never allow streaming past reserved declared_size
	remaining := u.declaredSize - offset
	if remaining < 0 {
		remaining = 0
	}
	limitedSrc := io.LimitReader(src, remaining+1)
	if clientIP, ok := ctx.Value(CtxClientIPKey).(string); ok && u.store.Bandwidth != nil {
		limitedSrc = u.store.Bandwidth.WrapReader(ctx, limitedSrc, clientIP, true)
	}

	expectedChunkB64, _ := ctx.Value(CtxChunkSHA256Key).(string)
	var chunkHash hash.Hash
	if expectedChunkB64 != "" {
		chunkHash = sha256.New()
	}

	bufPtr := copyBufPool.Get().(*[]byte)
	buf := *bufPtr
	defer copyBufPool.Put(bufPtr)

	var written int64
	var readErr error
	for {
		nr, rerr := limitedSrc.Read(buf)
		if nr > 0 {
			if written+int64(nr) > remaining {
				// Client tried to spoof Upload-Length and send extra bytes
				_ = f.Truncate(offset)
				return 0, handler.NewError("ERR_SIZE_EXCEEDED", "uploaded bytes exceed declared Upload-Length", http.StatusRequestEntityTooLarge)
			}
			nw, werr := f.Write(buf[:nr])
			if nw > 0 {
				written += int64(nw)
				_, _ = sh.Write(buf[:nw])
				_, _ = cr.Write(buf[:nw])
				if chunkHash != nil {
					_, _ = chunkHash.Write(buf[:nw])
				}
			}
			if werr != nil {
				readErr = werr
				break
			}
			if nw != nr {
				readErr = io.ErrShortWrite
				break
			}
		}
		if rerr != nil {
			if rerr != io.EOF {
				readErr = rerr
			}
			break
		}
	}

	// Optional per-chunk SHA-256 verification on complete chunk receipt
	if readErr == nil && expectedChunkB64 != "" && chunkHash != nil {
		expectedBytes, decErr := base64.StdEncoding.DecodeString(expectedChunkB64)
		actualBytes := chunkHash.Sum(nil)
		if decErr != nil || subtle.ConstantTimeCompare(expectedBytes, actualBytes) != 1 {
			_ = f.Truncate(offset)
			return 0, handler.NewError("ERR_CHECKSUM_MISMATCH", "chunk SHA-256 checksum mismatch", 460)
		}
	}

	// Persist durable checkpoint EVEN on partial write/disconnect!
	if written > 0 {
		newSHAState, mErr1 := sh.(encoding.BinaryMarshaler).MarshalBinary()
		newCRCState, mErr2 := cr.(encoding.BinaryMarshaler).MarshalBinary()
		if mErr1 == nil && mErr2 == nil {
			newOffset := offset + written
			ts := time.Now().Unix()
			newExp := time.Now().Add(u.store.Mgr.Cfg.StagingTTL).Unix()
			saveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			saveErr := u.store.Mgr.DB.WithWriteTx(saveCtx, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(saveCtx, `
					UPDATE upload_sessions
					SET received_bytes = ?, sha256_state = ?, crc32_state = ?, expires_at = ?, updated_at = ?
					WHERE upload_id = ?`, newOffset, newSHAState, newCRCState, newExp, ts, u.uploadID)
				return err
			})
			cancel()
			if saveErr == nil {
				u.receivedBytes = newOffset
			} else if readErr == nil {
				readErr = saveErr
			}
		}
	}

	return written, readErr
}

func (u *shareFunUpload) GetReader(ctx context.Context) (io.ReadCloser, error) {
	return nil, handler.NewError("ERR_DISABLED", "use dedicated download endpoint", http.StatusForbidden)
}

func (u *shareFunUpload) FinishUpload(ctx context.Context) error {
	// Fetch final hash states and verify owner/space are still active
	var received int64
	var shaState, crcState []byte
	var spaceStatus, intakeState, ownerStatus string
	var spaceTrashed, spaceExpires, ownerExpires sql.NullInt64
	err := u.store.Mgr.DB.Read.QueryRowContext(ctx, `
		SELECT u.received_bytes, u.sha256_state, u.crc32_state,
		       s.status, s.intake_state, s.trashed_at, s.expires_at,
		       a.status, a.expires_at
		FROM upload_sessions u
		JOIN spaces s ON s.id = u.space_id
		JOIN admins a ON a.id = s.owner_id
		WHERE u.upload_id = ?`, u.uploadID).Scan(&received, &shaState, &crcState, &spaceStatus, &intakeState, &spaceTrashed, &spaceExpires, &ownerStatus, &ownerExpires)
	if err != nil {
		return err
	}
	nowCheck := time.Now().Unix()
	if ownerStatus != "active" || (ownerExpires.Valid && ownerExpires.Int64 <= nowCheck) || spaceTrashed.Valid || spaceStatus == "revoked" || spaceStatus == "expired" || intakeState == "closed" || (spaceExpires.Valid && spaceExpires.Int64 <= nowCheck) {
		return handler.NewError("ERR_SPACE_REVOKED", "space or account is no longer active", http.StatusGone)
	}
	if received != u.declaredSize {
		return fmt.Errorf("incomplete upload: received %d != declared %d", received, u.declaredSize)
	}

	// Phase 2A: CAS uploading -> verifying
	now := time.Now().Unix()
	err = u.store.Mgr.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE files SET state = 'verifying', updated_at = ? WHERE file_id = ? AND state = 'uploading'`, now, u.fileID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errors.New("upload already finalizing or aborted")
		}
		_, err = tx.ExecContext(ctx, `UPDATE blobs SET state = 'verifying' WHERE blob_id = ?`, u.blobID)
		return err
	})
	if err != nil {
		return err
	}

	sh := sha256.New()
	cr := crc32.NewIEEE()
	_ = sh.(encoding.BinaryUnmarshaler).UnmarshalBinary(shaState)
	_ = cr.(encoding.BinaryUnmarshaler).UnmarshalBinary(crcState)
	shaHex := hex.EncodeToString(sh.Sum(nil))
	crcVal := cr.Sum32()

	stagingPath := u.store.Mgr.StagingPath(u.stagingFilename)
	blobPath := u.store.Mgr.BlobPath(u.storageKey)

	// fsync & strictly verify exact size on disk (NEVER zero-pad a short file!)
	f, err := os.OpenFile(stagingPath, os.O_RDWR, 0o600)
	if err != nil {
		_ = u.store.Mgr.markUploadFailedDB(context.Background(), u.uploadID, u.fileID, u.blobID, u.spaceID, u.uploaderSessionID, u.reservedBytes)
		if u.store.OnAbort != nil {
			u.store.OnAbort(u.uploadID)
		}
		return err
	}
	st, statErr := f.Stat()
	if statErr != nil || st.Size() < u.declaredSize {
		_ = f.Close()
		_ = os.Remove(stagingPath)
		_ = u.store.Mgr.markUploadFailedDB(context.Background(), u.uploadID, u.fileID, u.blobID, u.spaceID, u.uploaderSessionID, u.reservedBytes)
		if u.store.OnAbort != nil {
			u.store.OnAbort(u.uploadID)
		}
		return fmt.Errorf("staging file truncated or unreadable: statErr=%v", statErr)
	}
	if st.Size() > u.declaredSize {
		if err := f.Truncate(u.declaredSize); err != nil {
			_ = f.Close()
			return err
		}
	}
	_ = f.Sync()
	_ = f.Close()

	// Test-only failpoint: crash BEFORE rename
	if u.store.Mgr.Cfg.Env == "test" && u.store.Mgr.Cfg.TestFailpoint == "before_blob_move" {
		os.Exit(137)
	}

	// Phase 2B: Atomic same-mount rename staging -> blobs/<shard>/<blob_id>
	if err := u.store.Mgr.atomicMoveToBlob(stagingPath, blobPath); err != nil {
		_ = u.store.Mgr.markUploadFailedDB(context.Background(), u.uploadID, u.fileID, u.blobID, u.spaceID, u.uploaderSessionID, u.reservedBytes)
		if u.store.OnAbort != nil {
			u.store.OnAbort(u.uploadID)
		}
		return err
	}

	// Test-only failpoint: crash AFTER rename, BEFORE DB commit
	if u.store.Mgr.Cfg.Env == "test" {
		if u.store.Mgr.Cfg.TestFailpoint == "after_blob_move_before_commit" {
			os.Exit(137)
		}
		if u.store.PostRenameBeforeDBCommit != nil {
			if hookErr := u.store.PostRenameBeforeDBCommit(u.fileID, u.blobID); hookErr != nil {
				return hookErr
			}
		}
	}

	// Phase 3: Atomic DB commit -> ready using detached context so client disconnect after final byte NEVER orphans blob
	commitCtx, commitCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer commitCancel()
	committed, err := u.store.Mgr.commitPhase3DB(commitCtx, u.uploadID, u.fileID, u.blobID, u.spaceID, u.declaredSize, u.reservedBytes, shaHex, crcVal)
	if err != nil {
		if u.store.OnAbort != nil {
			u.store.OnAbort(u.uploadID)
		}
		return err
	}

	if committed && u.store.OnCommit != nil {
		u.store.OnCommit(CommitNotification{
			OwnerID:           u.ownerID,
			SpaceID:           u.spaceID,
			FileID:            u.fileID,
			UploadID:          u.uploadID,
			Name:              u.displayName,
			RelPath:           u.relPath,
			Size:              u.declaredSize,
			SHA256:            shaHex,
			UploaderSessionID: u.uploaderSessionID,
			UploaderName:      u.uploaderName,
			CommittedAt:       time.Now().Unix(),
		})
	}
	return nil
}

func (u *shareFunUpload) Terminate(ctx context.Context) error {
	_ = os.Remove(u.store.Mgr.StagingPath(u.stagingFilename))
	if u.store.OnAbort != nil {
		u.store.OnAbort(u.uploadID)
	}
	return u.store.Mgr.markUploadFailedDB(ctx, u.uploadID, u.fileID, u.blobID, u.spaceID, u.uploaderSessionID, u.reservedBytes)
}
