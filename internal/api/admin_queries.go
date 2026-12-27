package api

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"sharefun/internal/crypto"
)

func (s *Server) loadSpaceLinks(ctx context.Context, r *http.Request, spaceID string) ([]SpaceLinkDTO, error) {
	baseURL := s.basePublicURL(r)
	links := make([]SpaceLinkDTO, 0)
	tRows, err := s.DB.Read.QueryContext(ctx, `
		SELECT id, role, prefix, token_ciphertext, revoked_at, paused_at FROM space_tokens WHERE space_id = ? ORDER BY created_at ASC`, spaceID)
	if err != nil {
		return nil, err
	}
	defer tRows.Close()
	for tRows.Next() {
		var id, role, prefix, ct string
		var rev, paused sql.NullInt64
		if err := tRows.Scan(&id, &role, &prefix, &ct, &rev, &paused); err != nil {
			return nil, err
		}
		raw, decErr := s.KeyBox.DecryptString(ct)
		if decErr != nil && rev.Valid {
			continue
		}
		if decErr != nil {
			return nil, decErr
		}
		p := crypto.RoutePrefixForToken(prefix) + raw
		dto := SpaceLinkDTO{
			ID:      id,
			Role:    role,
			Prefix:  prefix,
			Token:   raw,
			Path:    p,
			URL:     baseURL + p,
			Revoked: rev.Valid,
			Paused:  paused.Valid,
		}
		if rev.Valid {
			v := rev.Int64
			dto.RevokedAt = &v
		}
		if paused.Valid {
			v := paused.Int64
			dto.PausedAt = &v
		}
		links = append(links, dto)
	}
	return links, tRows.Err()
}

func (s *Server) loadSpaceDTOForOwner(ctx context.Context, r *http.Request, ownerID, spaceID string, includeFiles, includeLinks bool) (*SpaceDTO, error) {
	var dto SpaceDTO
	var bidir, oneTime int
	var passHash, claimedBy sql.NullString
	var exp, purgeAt, trashedAt, batchClosedAt sql.NullInt64
	err := s.DB.Read.QueryRowContext(ctx, `
		SELECT s.id, s.mode, s.bidirectional, s.receive_policy, s.retention_policy, s.purge_at, s.trashed_at,
		       s.title, s.note, s.passcode_hash,
		       s.max_total_bytes, s.max_file_bytes, s.max_files, s.max_downloads,
		       s.used_bytes, s.reserved_bytes, s.file_count, s.one_time_consumed, s.claimed_by_session_id, s.batch_closed_at,
		       s.status, s.intake_state, s.expires_at, s.created_at, s.updated_at,
		       COUNT(b.blob_id),
		       COUNT(*) FILTER (WHERE f.state = 'uploading'),
		       COUNT(*) FILTER (WHERE f.state = 'verifying'),
		       COUNT(b.blob_id) FILTER (WHERE s.max_downloads <= 0 OR f.download_count < s.max_downloads),
		       COALESCE(SUM(f.download_count) FILTER (WHERE b.blob_id IS NOT NULL), 0)
		FROM spaces s
		LEFT JOIN files f ON f.space_id = s.id AND f.deleted_at IS NULL AND f.trashed_at IS NULL
			AND f.state IN ('uploading','verifying','ready')
		LEFT JOIN blobs b ON f.state = 'ready' AND b.blob_id = f.blob_id AND b.state = 'ready'
		WHERE s.id = ? AND s.owner_id = ?
		GROUP BY s.id`, spaceID, ownerID).Scan(
		&dto.ID, &dto.Mode, &bidir, &dto.ReceivePolicy, &dto.RetentionPolicy, &purgeAt, &trashedAt,
		&dto.Title, &dto.Note, &passHash,
		&dto.MaxTotalBytes, &dto.MaxFileBytes, &dto.MaxFiles, &dto.MaxDownloads,
		&dto.UsedBytes, &dto.ReservedBytes, &dto.FileCount, &oneTime, &claimedBy, &batchClosedAt,
		&dto.Status, &dto.IntakeState, &exp, &dto.CreatedAt, &dto.UpdatedAt,
		&dto.ReadyCount, &dto.UploadingCount, &dto.VerifyingCount, &dto.DownloadableCount, &dto.DownloadCount)
	if err != nil {
		return nil, err
	}
	dto.Bidirectional = bidir == 1
	dto.OneTimeConsumed = oneTime == 1
	dto.HasPasscode = passHash.Valid && passHash.String != ""
	if claimedBy.Valid {
		dto.ClaimedBySessionID = claimedBy.String
	}
	if batchClosedAt.Valid {
		v := batchClosedAt.Int64
		dto.BatchClosedAt = &v
	}
	if purgeAt.Valid {
		v := purgeAt.Int64
		dto.PurgeAt = &v
	}
	if trashedAt.Valid {
		v := trashedAt.Int64
		dto.TrashedAt = &v
	}
	if exp.Valid {
		v := exp.Int64
		dto.ExpiresAt = &v
		if (dto.Status == "active" || dto.Status == "paused") && v <= time.Now().Unix() {
			dto.Status = "expired"
			dto.IntakeState = "closed"
		}
	}

	if dto.Status == "active" && dto.TrashedAt == nil {
		intakeOpen := dto.IntakeState == "open" && !dto.OneTimeConsumed
		if err := s.DB.Read.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM space_tokens WHERE space_id = ? AND revoked_at IS NULL AND paused_at IS NULL
			AND (role != 'upload' OR ?)`, spaceID, intakeOpen).Scan(&dto.ActiveLinkCount); err != nil {
			return nil, err
		}
	}
	if includeLinks {
		dto.Links, err = s.loadSpaceLinks(ctx, r, spaceID)
		if err != nil {
			return nil, err
		}
	} else {
		dto.Links = []SpaceLinkDTO{}
	}

	if includeFiles {
		dto.Files, err = s.listSpaceFiles(ctx, spaceID, true, "")
		if err != nil {
			return nil, err
		}
	}
	return &dto, nil
}

func (s *Server) listSpaceFiles(ctx context.Context, spaceID string, includeInFlight bool, onlySessionID string) ([]FileDTO, error) {
	query := `
		SELECT f.file_id, f.space_id, f.original_name, f.rel_path, f.mime_type,
		       f.declared_size, f.actual_bytes, COALESCE(u.received_bytes, f.actual_bytes), f.state,
		       b.sha256, f.uploader_name, f.uploader_note, f.download_count, f.created_at, f.committed_at, f.trashed_at
		FROM files f
		JOIN blobs b ON b.blob_id = f.blob_id
		LEFT JOIN upload_sessions u ON u.file_id = f.file_id
		WHERE f.space_id = ? AND f.deleted_at IS NULL AND f.trashed_at IS NULL`
	args := []any{spaceID}
	if includeInFlight {
		query += ` AND (f.state IN ('uploading', 'verifying') OR (f.state='ready' AND b.state='ready'))`
	} else {
		query += ` AND f.state = 'ready' AND b.state = 'ready'`
	}
	if onlySessionID != "" {
		query += ` AND f.uploader_session_id = ?`
		args = append(args, onlySessionID)
	}
	query += ` ORDER BY f.created_at DESC, f.file_id DESC`

	rows, err := s.DB.Read.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]FileDTO, 0)
	for rows.Next() {
		var f FileDTO
		var committed, trashed sql.NullInt64
		if err := rows.Scan(&f.FileID, &f.SpaceID, &f.Name, &f.RelPath, &f.MimeType,
			&f.DeclaredSize, &f.Size, &f.UploadedBytes, &f.State,
			&f.SHA256, &f.UploaderName, &f.UploaderNote, &f.DownloadCount, &f.CreatedAt, &committed, &trashed); err == nil {
			if committed.Valid {
				v := committed.Int64
				f.CommittedAt = &v
			}
			if trashed.Valid {
				v := trashed.Int64
				f.TrashedAt = &v
			}
			out = append(out, f)
		} else {
			return nil, err
		}
	}
	return out, rows.Err()
}
