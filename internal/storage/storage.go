package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"sharefun/internal/config"
	"sharefun/internal/crypto"
	"sharefun/internal/db"
)

const DefaultTrashRetentionSeconds = int64(7 * 24 * 3600)

var (
	ErrInsufficientStorage = errors.New("insufficient disk space")
	ErrQuotaExceeded       = errors.New("quota exceeded")
	ErrUserQuotaExceeded   = errors.New("user storage quota exceeded")
	ErrFileTooLarge        = errors.New("file exceeds maximum allowed size")
	ErrMaxFilesExceeded    = errors.New("maximum file count reached")
	ErrSpaceUnavailable    = errors.New("space is not accepting uploads")
)

type StorageBreakdown struct {
	Send    int64 `json:"send"`
	Receive int64 `json:"receive"`
	Relay   int64 `json:"relay"`
	Trash   int64 `json:"trash"`
}

type UserUsage struct {
	StorageByMode    StorageBreakdown `json:"-"`                  // exposed explicitly in the user's own stats only
	LogicalUsedBytes int64            `json:"logical_used_bytes"` // live + trashed ready files (deleted_at IS NULL)
	LiveBytes        int64            `json:"live_bytes"`
	TrashedBytes     int64            `json:"trashed_bytes"`
	ReservedBytes    int64            `json:"reserved_bytes"`
	ActiveSpaceCount int64            `json:"active_space_count"`
	ActiveLinkCount  int64            `json:"active_link_count"`
	FileCount        int64            `json:"file_count"`
	TrashedFileCount int64            `json:"trashed_file_count"`
	OverQuota        bool             `json:"over_quota"`
}

type DiskStats struct {
	TotalBytes       int64 `json:"total_bytes"`
	AvailBytes       int64 `json:"avail_bytes"`
	EffectiveAvail   int64 `json:"effective_avail_bytes"`
	UsedByShareFun   int64 `json:"used_by_sharefun_bytes"` // Physical deduplicated blob bytes on disk
	LogicalBytes     int64 `json:"logical_bytes"`          // Logical sum across live files (includes forwarded refs)
	TrashedBytes     int64 `json:"trashed_bytes"`          // Files currently in Trash (recoverable)
	DeletingBytes    int64 `json:"deleting_bytes"`         // Unreferenced blobs awaiting physical purge
	ReservedBytes    int64 `json:"reserved_bytes"`
	SafetyFloorBytes int64 `json:"safety_floor_bytes"`
	LowDiskWarning   bool  `json:"low_disk_warning"`
	HardWatermarkHit bool  `json:"hard_watermark_hit"`
}

type GCReport struct {
	ReclaimedBytes      int64    `json:"reclaimed_bytes"`
	CleanedItems        int      `json:"cleaned_items"`
	StaleUploadsCleaned int      `json:"stale_uploads_cleaned"`
	VerifyingRecovered  int      `json:"verifying_recovered"`
	VerifyingRolledBack int      `json:"verifying_rolled_back"`
	AutoPurgedFiles     int      `json:"auto_purged_files"`
	PurgedBlobs         int      `json:"purged_blobs"`
	ReconciledRefCounts int      `json:"reconciled_ref_counts"`
	FailedUnlinks       int      `json:"failed_unlinks"`
	UnlinkErrors        []string `json:"unlink_errors,omitempty"`
}

// BlobLeaseTracker tracks active single-file and streaming ZIP downloads so GC never unlinks an in-use blob.
type BlobLeaseTracker struct {
	mu     sync.Mutex
	counts map[string]int
}

func NewBlobLeaseTracker() *BlobLeaseTracker {
	return &BlobLeaseTracker{counts: make(map[string]int)}
}

func (b *BlobLeaseTracker) Acquire(blobID string) {
	b.mu.Lock()
	b.counts[blobID]++
	b.mu.Unlock()
}

func (b *BlobLeaseTracker) Release(blobID string) {
	b.mu.Lock()
	if c := b.counts[blobID]; c <= 1 {
		delete(b.counts, blobID)
	} else {
		b.counts[blobID] = c - 1
	}
	b.mu.Unlock()
}

func (b *BlobLeaseTracker) IsLeased(blobID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.counts[blobID] > 0
}

type Manager struct {
	Cfg           *config.Config
	DB            *db.DB
	Leases        *BlobLeaseTracker
	RootDir       string
	MetaDir       string
	BackupDir     string
	StagingDir    string
	BlobsDir      string
	TrashDir      string
	QuarantineDir string
	TmpDir        string
	Logger        *slog.Logger
	OnUserExpired func(userID string)

	// Dynamic runtime limits synced from settings table
	mu                sync.RWMutex
	maxStorageBytes   int64
	maxFileBytes      int64
	minFreeBytes      int64
	blobPurgeGraceSec int64
}

func NewManager(cfg *config.Config, database *db.DB, logger *slog.Logger) (*Manager, error) {
	root, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	m := &Manager{
		Cfg:               cfg,
		DB:                database,
		Leases:            NewBlobLeaseTracker(),
		RootDir:           root,
		MetaDir:           filepath.Join(root, "meta"),
		BackupDir:         filepath.Join(root, "backups"),
		StagingDir:        filepath.Join(root, "storage", "staging"),
		BlobsDir:          filepath.Join(root, "storage", "blobs"),
		TrashDir:          filepath.Join(root, "storage", "trash"),
		QuarantineDir:     filepath.Join(root, "storage", "quarantine"),
		TmpDir:            filepath.Join(root, "tmp"),
		Logger:            logger,
		maxStorageBytes:   cfg.MaxStorageBytes,
		maxFileBytes:      cfg.MaxFileSizeBytes,
		minFreeBytes:      cfg.MinFreeDiskBytes,
		blobPurgeGraceSec: int64(cfg.BlobPurgeGrace.Seconds()),
	}
	for _, dir := range []string{m.MetaDir, m.BackupDir, m.StagingDir, m.BlobsDir, m.TrashDir, m.QuarantineDir, m.TmpDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", dir, err)
		}
	}
	if err := m.assertSameMountAndRename(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) UpdateRuntimeLimits(maxStorage, maxFile, minFree int64) {
	m.mu.Lock()
	if maxStorage >= 0 {
		m.maxStorageBytes = maxStorage
	}
	if maxFile > 0 {
		m.maxFileBytes = maxFile
	}
	if minFree > 0 {
		m.minFreeBytes = minFree
	}
	m.mu.Unlock()
}

func (m *Manager) UpdateBlobPurgeGrace(sec int64) {
	if sec < 0 {
		sec = 0
	}
	m.mu.Lock()
	m.blobPurgeGraceSec = sec
	m.mu.Unlock()
}

func (m *Manager) BlobPurgeGraceSeconds() int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.blobPurgeGraceSec
}

func (m *Manager) Limits() (maxStorage, maxFile, minFree int64) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.maxStorageBytes, m.maxFileBytes, m.minFreeBytes
}

func (m *Manager) assertSameMountAndRename() error {
	dirs := []string{m.StagingDir, m.BlobsDir, m.TrashDir, m.QuarantineDir}
	var baseDev uint64
	for i, d := range dirs {
		fi, err := os.Stat(d)
		if err != nil {
			return fmt.Errorf("stat %s: %w", d, err)
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			continue
		}
		dev := uint64(st.Dev)
		if i == 0 {
			baseDev = dev
		} else if dev != baseDev {
			return fmt.Errorf("storage dirs %s and %s are on different filesystems (EXDEV hazard)", dirs[0], d)
		}
	}
	probeSrc := filepath.Join(m.StagingDir, fmt.Sprintf(".probe.%d", os.Getpid()))
	probeDst := filepath.Join(m.BlobsDir, fmt.Sprintf(".probe.%d", os.Getpid()))
	if err := os.WriteFile(probeSrc, []byte("ok"), 0o600); err != nil {
		return fmt.Errorf("write probe: %w", err)
	}
	if err := os.Rename(probeSrc, probeDst); err != nil {
		_ = os.Remove(probeSrc)
		return fmt.Errorf("atomic rename probe failed: %w", err)
	}
	_ = os.Remove(probeDst)
	return nil
}

func (m *Manager) StagingPath(filename string) string {
	return filepath.Join(m.StagingDir, filename)
}

func (m *Manager) BlobPath(storageKey string) string {
	return filepath.Join(m.BlobsDir, filepath.FromSlash(storageKey))
}

func BlobStorageKey(blobID string) string {
	h := sha256.Sum256([]byte(blobID))
	hexStr := hex.EncodeToString(h[:2])
	return hexStr[:2] + "/" + hexStr[2:4] + "/" + blobID
}

// Overflow-safe check: a + b + add <= limit (when limit > 0).
func fitsTwoTermLimit(a, b, add, limit int64) bool {
	if limit <= 0 {
		return true
	}
	if a < 0 || b < 0 || add < 0 {
		return false
	}
	if a > limit {
		return false
	}
	rem := limit - a
	if b > rem {
		return false
	}
	return add <= rem-b
}

// FitsQuotaLimit checks a + b + add <= limit where limit < 0 means unlimited and limit == 0 means 0 bytes allowed.
func FitsQuotaLimit(a, b, add, limit int64) bool {
	if limit < 0 {
		return true
	}
	if a < 0 || b < 0 || add < 0 {
		return false
	}
	if a > limit {
		return false
	}
	rem := limit - a
	if b > rem {
		return false
	}
	return add <= rem-b
}

// StrictestPositive returns the smallest strictly positive limit across inputs, or -1 if none is positive.
func StrictestPositive(limits ...int64) int64 {
	best := int64(-1)
	for _, v := range limits {
		if v > 0 && (best <= 0 || v < best) {
			best = v
		}
	}
	return best
}

// QueryUserUsageTx computes authoritative logical usage + reserved bytes for one owner inside a DB transaction.
// LogicalUsedBytes includes BOTH live and trashed ready files (deleted_at IS NULL) so Trash retains quota until permanently emptied.
func QueryUserUsageTx(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, userID string, quotaBytes int64) (UserUsage, error) {
	var u UserUsage
	err := q.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(f.actual_bytes) FILTER (WHERE s.mode='send' AND f.trashed_at IS NULL AND s.trashed_at IS NULL),0),
			COALESCE(SUM(f.actual_bytes) FILTER (WHERE s.mode='receive' AND f.trashed_at IS NULL AND s.trashed_at IS NULL),0),
			COALESCE(SUM(f.actual_bytes) FILTER (WHERE s.mode='relay' AND f.trashed_at IS NULL AND s.trashed_at IS NULL),0),
			COALESCE(SUM(f.actual_bytes), 0),
			COALESCE(SUM(CASE WHEN f.trashed_at IS NOT NULL OR s.trashed_at IS NOT NULL THEN f.actual_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN f.trashed_at IS NULL AND s.trashed_at IS NULL THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN f.trashed_at IS NOT NULL OR s.trashed_at IS NOT NULL THEN 1 ELSE 0 END), 0)
		FROM files f
		JOIN spaces s ON s.id = f.space_id
		WHERE s.owner_id = ? AND f.state = 'ready' AND f.deleted_at IS NULL`, userID).Scan(
		&u.StorageByMode.Send, &u.StorageByMode.Receive, &u.StorageByMode.Relay,
		&u.LogicalUsedBytes, &u.TrashedBytes, &u.FileCount, &u.TrashedFileCount)
	if err != nil {
		return u, err
	}
	u.LiveBytes = u.LogicalUsedBytes - u.TrashedBytes
	u.StorageByMode.Trash = u.TrashedBytes
	if err := q.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(u.reserved_bytes), 0)
		FROM upload_sessions u
		JOIN spaces s ON s.id = u.space_id
		WHERE s.owner_id = ?`, userID).Scan(&u.ReservedBytes); err != nil {
		return u, err
	}
	now := time.Now().Unix()
	if err := q.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM spaces WHERE owner_id = ? AND status = 'active' AND trashed_at IS NULL
		AND (expires_at IS NULL OR expires_at > ?)`, userID, now).Scan(&u.ActiveSpaceCount); err != nil {
		return u, err
	}
	if err := q.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM space_tokens t JOIN spaces s ON s.id = t.space_id
		WHERE s.owner_id = ? AND s.trashed_at IS NULL AND s.status = 'active'
		AND (s.expires_at IS NULL OR s.expires_at > ?) AND t.revoked_at IS NULL AND t.paused_at IS NULL
		AND (t.role != 'upload' OR (s.intake_state = 'open' AND s.one_time_consumed = 0))`,
		userID, now).Scan(&u.ActiveLinkCount); err != nil {
		return u, err
	}
	if quotaBytes >= 0 && u.LogicalUsedBytes > quotaBytes {
		u.OverQuota = true
	}
	return u, nil
}

// GetUserUsage returns authoritative per-user logical usage from the read pool.
func (m *Manager) GetUserUsage(ctx context.Context, userID string, quotaBytes int64) (UserUsage, error) {
	return QueryUserUsageTx(ctx, m.DB.Read, userID, quotaBytes)
}

// Overflow-safe check: avail - unwritten - add >= floor.
func fitsDiskHeadroom(avail, unwritten, add, floor int64) bool {
	if avail < 0 || unwritten < 0 || add < 0 || floor < 0 {
		return false
	}
	if avail < floor {
		return false
	}
	spare := avail - floor
	if unwritten > spare {
		return false
	}
	return add <= spare-unwritten
}

func (m *Manager) statfsHeadroom() (total, avail, safetyFloor int64, err error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(m.BlobsDir, &fs); err != nil {
		return 0, 0, 0, err
	}
	total = int64(fs.Blocks) * int64(fs.Bsize)
	avail = int64(fs.Bavail) * int64(fs.Bsize)
	if m.Cfg.Env == "test" && m.Cfg.TestFreeBytes >= 0 {
		avail = m.Cfg.TestFreeBytes
		if total < avail {
			total = avail * 2
		}
	}

	_, _, minFree := m.Limits()
	dbCushion := m.DB.DBFileSize() * 2
	if m.Cfg.Env != "test" && dbCushion < 256*1024*1024 {
		dbCushion = 256 * 1024 * 1024
	}
	ratioFloor := int64(float64(total) * (1.0 - m.Cfg.MaxDiskUsageRatio))
	if m.Cfg.Env == "test" && m.Cfg.TestFreeBytes >= 0 {
		ratioFloor = 0
		dbCushion = 0
	}
	safetyFloor = minFree + dbCushion
	if ratioFloor > safetyFloor {
		safetyFloor = ratioFloor
	}
	return total, avail, safetyFloor, nil
}

// DiskStats computes real statfs free space alongside physical vs logical ShareFUN usage.
func (m *Manager) DiskStats(ctx context.Context) (DiskStats, error) {
	total, avail, safetyFloor, err := m.statfsHeadroom()
	if err != nil {
		return DiskStats{}, err
	}

	var unwrittenReserved, totalReserved int64
	_ = m.DB.Read.QueryRowContext(ctx, `SELECT COALESCE(SUM(MAX(0, reserved_bytes - received_bytes)), 0), COALESCE(SUM(reserved_bytes), 0) FROM upload_sessions`).Scan(&unwrittenReserved, &totalReserved)

	var physicalUsed, deletingBytes int64
	_ = m.DB.Read.QueryRowContext(ctx, `SELECT COALESCE(SUM(size_bytes), 0) FROM blobs WHERE state IN ('ready', 'verifying')`).Scan(&physicalUsed)
	_ = m.DB.Read.QueryRowContext(ctx, `SELECT COALESCE(SUM(size_bytes), 0) FROM blobs WHERE state = 'deleting'`).Scan(&deletingBytes)

	var logicalBytes, trashedBytes int64
	_ = m.DB.Read.QueryRowContext(ctx, `
		SELECT
			COALESCE(SUM(CASE WHEN f.trashed_at IS NULL AND s.trashed_at IS NULL THEN f.actual_bytes ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN f.trashed_at IS NOT NULL OR s.trashed_at IS NOT NULL THEN f.actual_bytes ELSE 0 END), 0)
		FROM files f
		JOIN spaces s ON s.id = f.space_id
		WHERE f.state = 'ready' AND f.deleted_at IS NULL`).Scan(&logicalBytes, &trashedBytes)

	effectiveAvail := avail - unwrittenReserved
	if effectiveAvail < 0 {
		effectiveAvail = 0
	}
	usedRatio := 0.0
	if total > 0 {
		usedRatio = 1.0 - float64(effectiveAvail)/float64(total)
	}
	return DiskStats{
		TotalBytes:       total,
		AvailBytes:       avail,
		EffectiveAvail:   effectiveAvail,
		UsedByShareFun:   physicalUsed,
		LogicalBytes:     logicalBytes,
		TrashedBytes:     trashedBytes,
		DeletingBytes:    deletingBytes,
		ReservedBytes:    totalReserved,
		SafetyFloorBytes: safetyFloor,
		LowDiskWarning:   usedRatio >= 0.80 || effectiveAvail <= safetyFloor*2,
		HardWatermarkHit: effectiveAvail <= safetyFloor,
	}, nil
}

// ReconcileVerifying recovers or rolls back files stuck in 'verifying' older than minAge.
// Called with minAge=0 on startup and minAge=60s during periodic GC.
func (m *Manager) ReconcileVerifying(ctx context.Context, minAge time.Duration) (recoveredCount, rolledBackCount int) {
	cutoff := time.Now().Unix() - int64(minAge.Seconds())
	type verifyingRow struct {
		fileID, blobID, spaceID, storageKey, uploadID, stagingName, uploaderSess string
		declaredSize, reservedBytes                                              int64
	}
	var stuck []verifyingRow
	rows, err := m.DB.Read.QueryContext(ctx, `
		SELECT f.file_id, f.blob_id, f.space_id, b.storage_key, u.upload_id, u.staging_filename,
		       f.uploader_session_id, f.declared_size, u.reserved_bytes
		FROM files f
		JOIN blobs b ON b.blob_id = f.blob_id
		JOIN upload_sessions u ON u.file_id = f.file_id
		WHERE f.state = 'verifying' AND f.updated_at <= ?`, cutoff)
	if err == nil {
		for rows.Next() {
			var r verifyingRow
			if rows.Scan(&r.fileID, &r.blobID, &r.spaceID, &r.storageKey, &r.uploadID, &r.stagingName, &r.uploaderSess, &r.declaredSize, &r.reservedBytes) == nil {
				stuck = append(stuck, r)
			}
		}
		rows.Close()
	}

	for _, r := range stuck {
		blobPath := m.BlobPath(r.storageKey)
		stagingPath := m.StagingPath(r.stagingName)
		recovered := false

		// Case A: Crash happened AFTER rename(2), BEFORE DB commit
		if st, err := os.Stat(blobPath); err == nil && st.Size() == r.declaredSize {
			if shaHex, crcVal, err := computeFileHashes(blobPath); err == nil {
				_ = os.Chmod(blobPath, 0o400)
				if committed, err := m.commitPhase3DB(ctx, r.uploadID, r.fileID, r.blobID, r.spaceID, st.Size(), r.reservedBytes, shaHex, crcVal); err == nil && committed {
					m.Logger.Info("reconciled post-rename verifying commit", "file_id", r.fileID)
					recovered = true
					recoveredCount++
				}
			}
		} else if st, err := os.Stat(stagingPath); err == nil && st.Size() == r.declaredSize {
			// Case B: Crash happened BEFORE rename(2)
			if shaHex, crcVal, err := computeFileHashes(stagingPath); err == nil {
				if err := m.atomicMoveToBlob(stagingPath, blobPath); err == nil {
					if committed, err := m.commitPhase3DB(ctx, r.uploadID, r.fileID, r.blobID, r.spaceID, st.Size(), r.reservedBytes, shaHex, crcVal); err == nil && committed {
						m.Logger.Info("reconciled pre-rename verifying commit", "file_id", r.fileID)
						recovered = true
						recoveredCount++
					}
				}
			}
		}

		if !recovered {
			_ = os.Remove(stagingPath)
			_ = os.Remove(blobPath)
			_ = m.markUploadFailedDB(ctx, r.uploadID, r.fileID, r.blobID, r.spaceID, r.uploaderSess, r.reservedBytes)
			m.Logger.Warn("rolled back incomplete verifying upload", "file_id", r.fileID)
			rolledBackCount++
		}
	}
	return recoveredCount, rolledBackCount
}

// StartupReconcile runs synchronously before HTTP listens to recover interrupted commits, clean orphans, and sync ledgers.
func (m *Manager) StartupReconcile(ctx context.Context) error {
	// 1. Clean tmp/
	if entries, err := os.ReadDir(m.TmpDir); err == nil {
		for _, e := range entries {
			_ = os.RemoveAll(filepath.Join(m.TmpDir, e.Name()))
		}
	}

	// 2. Recover files stuck in 'verifying' (crash before or after atomic rename)
	m.ReconcileVerifying(ctx, 0)

	// 3. Reconcile blob ref_count before checking deleting blobs (heals any interrupted multi-ref deletion)
	_ = m.reconcileBlobRefCounts(ctx)

	// 4. Complete interrupted 'deleting' blobs whose delete_after has elapsed (with real unlink error observation)
	now := time.Now().Unix()
	delRows, err := m.DB.Read.QueryContext(ctx, `SELECT blob_id, storage_key FROM blobs WHERE state = 'deleting' AND ref_count = 0 AND (delete_after IS NULL OR delete_after <= ?)`, now)
	if err == nil {
		type delBlob struct{ id, key string }
		var toDel []delBlob
		for delRows.Next() {
			var d delBlob
			if delRows.Scan(&d.id, &d.key) == nil {
				toDel = append(toDel, d)
			}
		}
		delRows.Close()
		for _, d := range toDel {
			if err := os.Remove(m.BlobPath(d.key)); err != nil && !errors.Is(err, os.ErrNotExist) {
				m.Logger.Warn("startup failed to unlink deleting blob; will retry", "blob_id", d.id, "err", err)
				continue
			}
			_ = m.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE blobs SET state = 'purged' WHERE blob_id = ? AND state = 'deleting'`, d.id)
				return err
			})
		}
	}

	// 5. Sweep staging/ orphans not present in upload_sessions
	activeStaging := make(map[string]struct{})
	sRows, err := m.DB.Read.QueryContext(ctx, `SELECT staging_filename FROM upload_sessions`)
	if err == nil {
		for sRows.Next() {
			var name string
			if sRows.Scan(&name) == nil {
				activeStaging[name] = struct{}{}
			}
		}
		sRows.Close()
	}
	if entries, err := os.ReadDir(m.StagingDir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".probe.") {
				_ = os.Remove(filepath.Join(m.StagingDir, e.Name()))
				continue
			}
			if _, ok := activeStaging[e.Name()]; !ok {
				_ = os.RemoveAll(filepath.Join(m.StagingDir, e.Name()))
				m.Logger.Info("removed orphan staging file", "file", e.Name())
			}
		}
	}

	// 6. Quarantine unrecognized blobs on disk (protects against accidental DB restore skew)
	knownBlobs := make(map[string]struct{})
	bRows, err := m.DB.Read.QueryContext(ctx, `SELECT storage_key FROM blobs WHERE state IN ('ready', 'verifying', 'deleting')`)
	if err == nil {
		for bRows.Next() {
			var key string
			if bRows.Scan(&key) == nil {
				knownBlobs[key] = struct{}{}
			}
		}
		bRows.Close()
	}
	_ = filepath.WalkDir(m.BlobsDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(m.BlobsDir, p)
		if err != nil {
			return nil
		}
		key := filepath.ToSlash(rel)
		if _, ok := knownBlobs[key]; !ok {
			qName := strings.ReplaceAll(key, "/", "_")
			_ = os.Rename(p, filepath.Join(m.QuarantineDir, qName))
			m.Logger.Warn("quarantined unrecognized blob", "key", key)
		}
		return nil
	})

	// 7. Reconcile space quota ledgers from authoritative rows (excluding trashed/deleted)
	return m.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		ts := time.Now().Unix()
		_, err := tx.ExecContext(ctx, `
			UPDATE spaces SET
				used_bytes = COALESCE((SELECT SUM(actual_bytes) FROM files WHERE space_id = spaces.id AND state = 'ready' AND deleted_at IS NULL AND trashed_at IS NULL), 0),
				reserved_bytes = COALESCE((SELECT SUM(reserved_bytes) FROM upload_sessions WHERE space_id = spaces.id), 0),
				file_count = COALESCE((SELECT COUNT(*) FROM files WHERE space_id = spaces.id AND state IN ('uploading', 'verifying', 'ready') AND deleted_at IS NULL AND trashed_at IS NULL), 0),
				updated_at = ?`, ts)
		return err
	})
}

func (m *Manager) reconcileBlobRefCounts(ctx context.Context) int {
	var reconciled int
	_ = m.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			UPDATE blobs
			SET ref_count = COALESCE((SELECT COUNT(*) FROM files WHERE files.blob_id = blobs.blob_id AND files.deleted_at IS NULL AND files.state IN ('uploading', 'verifying', 'ready')), 0)
			WHERE state IN ('staged', 'verifying', 'ready', 'deleting')
			  AND ref_count != COALESCE((SELECT COUNT(*) FROM files WHERE files.blob_id = blobs.blob_id AND files.deleted_at IS NULL AND files.state IN ('uploading', 'verifying', 'ready')), 0)`)
		if err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				reconciled = int(n)
			}
		}
		// Safety guard: never leave a blob with live refs in 'deleting' state
		_, _ = tx.ExecContext(ctx, `UPDATE blobs SET state = 'ready', delete_after = NULL WHERE state = 'deleting' AND ref_count > 0`)
		return nil
	})
	return reconciled
}

// RunGC wraps RunGCWithReport for callers expecting the legacy 2-value signature.
func (m *Manager) RunGC(ctx context.Context) (reclaimedBytes int64, cleanedItems int) {
	rep := m.RunGCWithReport(ctx)
	return rep.ReclaimedBytes, rep.CleanedItems
}

// RunGCWithReport executes one cleanup cycle with strict data-safety invariants:
// - NEVER deletes owner files just because a space or link was revoked or expired (unless retention_policy='auto_purge' and purge_at <= now).
// - Purges expired Trash items past retention window.
// - Never unlinks leased blobs or while backup gc_blob_purge_pause lock is held.
// - Observes non-ENOENT unlink failures and keeps blob in 'deleting' for retry.
func (m *Manager) RunGCWithReport(ctx context.Context) GCReport {
	var rep GCReport
	now := time.Now().Unix()

	// 1. Reclaim expired upload sessions
	type staleSess struct {
		uploadID, fileID, blobID, spaceID, stagingName, uploaderSess string
		reserved                                                     int64
	}
	var stales []staleSess
	rows, err := m.DB.Read.QueryContext(ctx, `SELECT upload_id, file_id, blob_id, space_id, staging_filename, uploader_session_id, reserved_bytes FROM upload_sessions WHERE expires_at <= ? LIMIT 100`, now)
	if err == nil {
		for rows.Next() {
			var s staleSess
			if rows.Scan(&s.uploadID, &s.fileID, &s.blobID, &s.spaceID, &s.stagingName, &s.uploaderSess, &s.reserved) == nil {
				stales = append(stales, s)
			}
		}
		rows.Close()
	}
	for _, s := range stales {
		if st, err := os.Stat(m.StagingPath(s.stagingName)); err == nil {
			rep.ReclaimedBytes += st.Size()
		}
		_ = os.Remove(m.StagingPath(s.stagingName))
		_ = m.markUploadFailedDB(ctx, s.uploadID, s.fileID, s.blobID, s.spaceID, s.uploaderSess, s.reserved)
		rep.StaleUploadsCleaned++
		rep.CleanedItems++
	}

	// 2. Recover/rollback stale verifying rows (>60s old)
	rec, rb := m.ReconcileVerifying(ctx, 60*time.Second)
	rep.VerifyingRecovered = rec
	rep.VerifyingRolledBack = rb
	rep.CleanedItems += rec + rb

	// 3. Mark TTL-expired spaces as expired; ONLY purge files when explicitly scheduled via retention_policy='auto_purge' OR Trash retention expired!
	grace := m.BlobPurgeGraceSeconds()
	trashCutoff := now - DefaultTrashRetentionSeconds
	_ = m.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, _ = tx.ExecContext(ctx, `
			UPDATE spaces
			SET status = 'expired', intake_state = 'closed', updated_at = ?
			WHERE status IN ('active', 'paused') AND expires_at IS NOT NULL AND expires_at <= ?`, now, now)

		// ONLY delete files that explicitly opted into auto_purge past purge_at OR sat in Trash past retention!
		// Revoking a link/space NEVER deletes owner files (ShareFUN 1.0 P0.1).
		eRows, err := tx.QueryContext(ctx, `
			SELECT f.file_id, f.blob_id, f.space_id, f.actual_bytes, f.trashed_at, s.trashed_at
			FROM files f
			JOIN spaces s ON s.id = f.space_id
			WHERE f.state = 'ready' AND f.deleted_at IS NULL
			  AND (
			        (s.retention_policy = 'auto_purge' AND s.purge_at IS NOT NULL AND s.purge_at <= ?)
			     OR (f.trashed_at IS NOT NULL AND f.trashed_at <= ?)
			     OR (s.trashed_at IS NOT NULL AND s.trashed_at <= ?)
			  )
			LIMIT 200`, now, trashCutoff, trashCutoff)
		if err != nil {
			return err
		}
		type expFile struct {
			fileID, blobID, spaceID string
			size                    int64
			fileTrashed             sql.NullInt64
			spaceTrashed            sql.NullInt64
		}
		var exp []expFile
		for eRows.Next() {
			var ef expFile
			if eRows.Scan(&ef.fileID, &ef.blobID, &ef.spaceID, &ef.size, &ef.fileTrashed, &ef.spaceTrashed) == nil {
				exp = append(exp, ef)
			}
		}
		eRows.Close()

		for _, ef := range exp {
			newState := "expired"
			if ef.fileTrashed.Valid || ef.spaceTrashed.Valid {
				newState = "deleted"
			}
			_, _ = tx.ExecContext(ctx, `UPDATE files SET state = ?, deleted_at = ?, updated_at = ? WHERE file_id = ?`, newState, now, now, ef.fileID)
			if !ef.fileTrashed.Valid && !ef.spaceTrashed.Valid {
				_, _ = tx.ExecContext(ctx, `UPDATE spaces SET used_bytes = MAX(0, used_bytes - ?), file_count = MAX(0, file_count - 1), updated_at = ? WHERE id = ?`, ef.size, now, ef.spaceID)
			}
			_, _ = tx.ExecContext(ctx, `UPDATE blobs SET ref_count = MAX(0, ref_count - 1) WHERE blob_id = ?`, ef.blobID)
			_, _ = tx.ExecContext(ctx, `UPDATE blobs SET state = 'deleting', delete_after = ? WHERE blob_id = ? AND ref_count = 0 AND state = 'ready'`, now+grace, ef.blobID)
			rep.AutoPurgedFiles++
			rep.CleanedItems++
		}

		// Delete completely empty trashed spaces past trash retention
		_, _ = tx.ExecContext(ctx, `
			DELETE FROM spaces
			WHERE trashed_at IS NOT NULL AND trashed_at <= ?
			  AND NOT EXISTS (SELECT 1 FROM files WHERE files.space_id = spaces.id AND files.deleted_at IS NULL)`, trashCutoff)

		_, _ = tx.ExecContext(ctx, `DELETE FROM admin_sessions WHERE expires_at <= ?`, now)
		_, _ = tx.ExecContext(ctx, `DELETE FROM guest_sessions WHERE MAX(expires_at, renewable_until) <= ?`, now)
		_, _ = tx.ExecContext(ctx, `DELETE FROM download_leases WHERE expires_at <= ?`, now)
		return nil
	})

	// 3b. Enforce expired user accounts proactively in background GC (idempotent; preserves files/blobs)
	if m.OnUserExpired != nil {
		var expiredUsers []string
		if uRows, uErr := m.DB.Read.QueryContext(ctx, `
			SELECT id FROM admins
			WHERE expires_at IS NOT NULL AND expires_at <= ? AND role != 'owner'`, now); uErr == nil {
			for uRows.Next() {
				var uid string
				if uRows.Scan(&uid) == nil {
					expiredUsers = append(expiredUsers, uid)
				}
			}
			uRows.Close()
		}
		for _, uid := range expiredUsers {
			m.OnUserExpired(uid)
		}
	}

	// 4. Reconcile ref_counts before physical unlink
	rep.ReconciledRefCounts = m.reconcileBlobRefCounts(ctx)

	// 5. Physically unlink 'deleting' blobs only when ref_count == 0, not leased, and no backup pause lock
	var lockCount int
	_ = m.DB.Read.QueryRowContext(ctx, `SELECT COUNT(*) FROM system_locks WHERE lock_name = 'gc_blob_purge_pause' AND expires_at > ?`, now).Scan(&lockCount)
	if lockCount == 0 {
		type delBlob struct {
			id, key string
			size    int64
		}
		var candidates []delBlob
		bRows, err := m.DB.Read.QueryContext(ctx, `SELECT blob_id, storage_key, size_bytes FROM blobs WHERE state = 'deleting' AND ref_count = 0 AND (delete_after IS NULL OR delete_after <= ?) LIMIT 100`, now)
		if err == nil {
			for bRows.Next() {
				var d delBlob
				if bRows.Scan(&d.id, &d.key, &d.size) == nil {
					candidates = append(candidates, d)
				}
			}
			bRows.Close()
		}
		for _, d := range candidates {
			if m.Leases.IsLeased(d.id) {
				continue
			}
			if err := os.Remove(m.BlobPath(d.key)); err != nil && !errors.Is(err, os.ErrNotExist) {
				rep.FailedUnlinks++
				rep.UnlinkErrors = append(rep.UnlinkErrors, fmt.Sprintf("%s: %v", d.id, err))
				m.Logger.Warn("gc failed to unlink blob; preserving deleting state for retry", "blob_id", d.id, "err", err)
				continue
			}
			rep.ReclaimedBytes += d.size
			rep.PurgedBlobs++
			rep.CleanedItems++
			_ = m.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `UPDATE blobs SET state = 'purged' WHERE blob_id = ? AND state = 'deleting' AND ref_count = 0`, d.id)
				return err
			})
		}
	}

	m.DB.CheckpointWAL()
	return rep
}

func (m *Manager) atomicMoveToBlob(stagingPath, blobPath string) error {
	dir := filepath.Dir(blobPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Rename(stagingPath, blobPath); err != nil {
		return err
	}
	_ = os.Chmod(blobPath, 0o400)
	syncDir(dir)
	syncDir(m.StagingDir)
	return nil
}

func (m *Manager) commitPhase3DB(ctx context.Context, uploadID, fileID, blobID, spaceID string, actualBytes, reservedBytes int64, shaHex string, crcVal uint32) (bool, error) {
	now := time.Now().Unix()
	var committed bool
	err := m.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE files SET state = 'ready', actual_bytes = ?, committed_at = ?, updated_at = ? WHERE file_id = ? AND state = 'verifying'`, actualBytes, now, now, fileID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			// Already committed or rolled back by another reconciler
			committed = false
			return nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE blobs SET state = 'ready', size_bytes = ?, sha256 = ?, crc32 = ?, ready_at = ? WHERE blob_id = ?`, actualBytes, shaHex, int64(crcVal), now, blobID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spaces SET reserved_bytes = MAX(0, reserved_bytes - ?), used_bytes = used_bytes + ?, updated_at = ? WHERE id = ?`, reservedBytes, actualBytes, now, spaceID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM upload_sessions WHERE upload_id = ?`, uploadID); err != nil {
			return err
		}
		// The event and the ready transition commit together, including when the
		// crash reconciler finishes the transfer. Do not copy filenames or tokens
		// into a second store; the activity projection resolves live metadata.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO audit_events(id,event_type,actor,space_id,target_type,target_id,created_at)
			VALUES (?, 'FILE_READY', 'transfer', ?, 'file', ?, ?)`, crypto.NewID(), spaceID, fileID, now); err != nil {
			return err
		}
		committed = true
		return nil
	})
	return committed, err
}

// ReleaseOneTimeClaimIfEmptyTx releases a one_time receive claim if the claimer has 0 remaining ready/active files and batch is still open.
func ReleaseOneTimeClaimIfEmptyTx(ctx context.Context, tx *sql.Tx, spaceID, uploaderSessionID string, now int64) {
	if spaceID == "" || uploaderSessionID == "" {
		return
	}
	var remaining int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM files
		WHERE space_id = ? AND uploader_session_id = ? AND deleted_at IS NULL AND trashed_at IS NULL AND state IN ('uploading', 'verifying', 'ready')`,
		spaceID, uploaderSessionID).Scan(&remaining); err == nil && remaining == 0 {
		_, _ = tx.ExecContext(ctx, `
			UPDATE spaces
			SET claimed_by_session_id = NULL, claimed_at = NULL, updated_at = ?
			WHERE id = ? AND mode = 'receive' AND receive_policy = 'one_time'
			  AND claimed_by_session_id = ? AND one_time_consumed = 0 AND batch_closed_at IS NULL`,
			now, spaceID, uploaderSessionID)
	}
}

func (m *Manager) markUploadFailedDB(ctx context.Context, uploadID, fileID, blobID, spaceID, uploaderSessionID string, reservedBytes int64) error {
	now := time.Now().Unix()
	return m.DB.WithWriteTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE files SET state = 'failed', updated_at = ? WHERE file_id = ? AND state IN ('uploading', 'verifying')`, now, fileID)
		if err != nil {
			return err
		}
		changed, _ := res.RowsAffected()
		_, _ = tx.ExecContext(ctx, `UPDATE blobs SET state = 'purged', ref_count = 0 WHERE blob_id = ? AND state IN ('staged', 'verifying')`, blobID)
		if changed > 0 {
			_, _ = tx.ExecContext(ctx, `UPDATE spaces SET reserved_bytes = MAX(0, reserved_bytes - ?), file_count = MAX(0, file_count - 1), updated_at = ? WHERE id = ?`, reservedBytes, now, spaceID)
		}
		_, _ = tx.ExecContext(ctx, `DELETE FROM upload_sessions WHERE upload_id = ?`, uploadID)
		ReleaseOneTimeClaimIfEmptyTx(ctx, tx, spaceID, uploaderSessionID, now)
		return nil
	})
}

func syncDir(path string) {
	if d, err := os.Open(path); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

func computeFileHashes(path string) (string, uint32, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	sh := sha256.New()
	cr := crc32.NewIEEE()
	buf := make([]byte, 256*1024)
	if _, err := io.CopyBuffer(io.MultiWriter(sh, cr), f, buf); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(sh.Sum(nil)), cr.Sum32(), nil
}
