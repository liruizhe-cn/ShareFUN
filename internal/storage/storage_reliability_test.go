package storage_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tus/tusd/v2/pkg/handler"

	"sharefun/internal/config"
	"sharefun/internal/crypto"
	"sharefun/internal/db"
	"sharefun/internal/storage"
)

func newStorageHarness(t *testing.T, mutate func(*config.Config)) (*storage.Manager, *storage.ShareFunStore, *db.DB, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Load()
	cfg.Env = "test"
	cfg.DataDir = dir
	cfg.MinFreeDiskBytes = 1024 * 1024
	cfg.BlobPurgeGrace = 0
	if mutate != nil {
		mutate(cfg)
	}
	database, err := db.Open(filepath.Join(dir, "meta"), filepath.Join(dir, "backups"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mgr, err := storage.NewManager(cfg, database, logger)
	if err != nil {
		t.Fatalf("storage.NewManager: %v", err)
	}
	store := &storage.ShareFunStore{Mgr: mgr}
	return mgr, store, database, dir
}

const testOwnerID = "owner-test-0001"

func insertTestSpace(t *testing.T, database *db.DB, mode, policy string) string {
	t.Helper()
	id := crypto.NewID()
	now := time.Now().Unix()
	err := database.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		_, _ = tx.Exec(`
			INSERT OR IGNORE INTO admins (
				id, username, normalized_username, password_hash, role, status,
				can_send, can_receive, can_relay, can_permanent_receive,
				quota_bytes, max_file_bytes, max_expiry_seconds, session_version,
				totp_enabled, last_totp_step, created_at, updated_at
			) VALUES (?, 'owner', 'owner', '!test', 'owner', 'active', 1, 1, 1, 1, -1, -1, -1, 1, 0, 0, ?, ?)`,
			testOwnerID, now, now)
		_, err := tx.Exec(`
			INSERT INTO spaces (id, owner_id, mode, bidirectional, receive_policy, retention_policy, title, note, status, intake_state, created_at, updated_at)
			VALUES (?, ?, ?, 0, ?, 'retain', 'test', '', 'active', 'open', ?, ?)`, id, testOwnerID, mode, policy, now, now)
		return err
	})
	if err != nil {
		t.Fatalf("insert space: %v", err)
	}
	return id
}

func TestStorageGlobalQuotaDeterministicBarrier30Runs(t *testing.T) {
	for run := 0; run < 30; run++ {
		_, store, database, _ := newStorageHarness(t, func(c *config.Config) {
			c.MaxStorageBytes = 5 << 20 // 5 MiB budget
		})
		const workers = 8
		spaces := make([]string, workers)
		for i := 0; i < workers; i++ {
			spaces[i] = insertTestSpace(t, database, "receive", "multi")
		}

		var wg sync.WaitGroup
		start := make(chan struct{})
		results := make(chan error, workers)

		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				ctx := context.WithValue(context.Background(), storage.CtxUploadAuthKey, storage.UploadAuth{
					ActorType:         "guest",
					SpaceID:           spaces[idx],
					UploaderSessionID: fmt.Sprintf("sess-%d", idx),
				})
				<-start
				_, err := store.NewUpload(ctx, handler.FileInfo{
					Size:     2 << 20, // 2 MiB each
					MetaData: handler.MetaData{"filename": fmt.Sprintf("f%d.bin", idx)},
				})
				results <- err
			}(i)
		}
		close(start)
		wg.Wait()
		close(results)

		accepted := 0
		for err := range results {
			if err == nil {
				accepted++
			}
		}
		var reserved int64
		if err := database.Read.QueryRow(`SELECT COALESCE(SUM(reserved_bytes), 0) FROM upload_sessions`).Scan(&reserved); err != nil {
			t.Fatal(err)
		}
		if accepted != 2 || reserved != 4<<20 {
			t.Fatalf("run %d: accepted=%d reserved=%d; want 2 and %d", run, accepted, reserved, 4<<20)
		}
	}
}

func TestStorageQuotaOverflowGuard(t *testing.T) {
	_, store, database, _ := newStorageHarness(t, func(c *config.Config) {
		c.MaxStorageBytes = 10 << 20
		c.MaxFileSizeBytes = 0 // disable single-file cap to specifically exercise overflow guard
	})
	spaceID := insertTestSpace(t, database, "send", "multi")
	ctx := context.WithValue(context.Background(), storage.CtxUploadAuthKey, storage.UploadAuth{
		ActorType:         "user",
		UserID:            testOwnerID,
		UserRole:          "owner",
		SpaceID:           spaceID,
		UploaderSessionID: "user:" + testOwnerID,
	})
	if _, err := store.NewUpload(ctx, handler.FileInfo{
		Size:     math.MaxInt64,
		MetaData: handler.MetaData{"filename": "huge.bin"},
	}); err == nil {
		t.Fatal("expected math.MaxInt64 upload to be rejected without integer overflow")
	}
}

func TestStorageCrashWindowPostRenameRecovery(t *testing.T) {
	mgr, store, database, _ := newStorageHarness(t, nil)
	spaceID := insertTestSpace(t, database, "send", "multi")

	// Inject deterministic crash right after atomicMoveToBlob, before commitPhase3DB
	store.PostRenameBeforeDBCommit = func(fileID, blobID string) error {
		return errors.New("simulated crash right after rename before DB commit")
	}

	ctx := context.WithValue(context.Background(), storage.CtxUploadAuthKey, storage.UploadAuth{
		ActorType:         "user",
		UserID:            testOwnerID,
		UserRole:          "owner",
		SpaceID:           spaceID,
		UploaderSessionID: "user:" + testOwnerID,
	})
	payload := []byte("critical photo bytes that must survive post-rename crash")
	up, err := store.NewUpload(ctx, handler.FileInfo{
		Size:     int64(len(payload)),
		MetaData: handler.MetaData{"filename": "photo.raw"},
	})
	if err != nil {
		t.Fatalf("NewUpload: %v", err)
	}
	if _, err := up.WriteChunk(ctx, 0, bytes.NewReader(payload)); err != nil {
		t.Fatalf("WriteChunk: %v", err)
	}
	if err := up.FinishUpload(ctx); err == nil {
		t.Fatal("expected injected crash error")
	}

	// Verify DB is genuinely stuck in 'verifying' before recovery
	var state string
	if err := database.Read.QueryRow(`SELECT state FROM files WHERE space_id = ?`, spaceID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "verifying" {
		t.Fatalf("expected file stuck in verifying before reconcile, got %q", state)
	}

	// Run StartupReconcile -> MUST recover file to 'ready' with exact SHA-256 and zero reserved_bytes!
	if err := mgr.StartupReconcile(context.Background()); err != nil {
		t.Fatalf("StartupReconcile: %v", err)
	}
	var gotState, key string
	var usedBytes, reservedBytes int64
	if err := database.Read.QueryRow(`SELECT f.state, b.storage_key FROM files f JOIN blobs b ON b.blob_id = f.blob_id WHERE f.space_id = ?`, spaceID).Scan(&gotState, &key); err != nil {
		t.Fatal(err)
	}
	if err := database.Read.QueryRow(`SELECT used_bytes, reserved_bytes FROM spaces WHERE id = ?`, spaceID).Scan(&usedBytes, &reservedBytes); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(mgr.BlobPath(key))
	if gotState != "ready" || err != nil || !bytes.Equal(data, payload) || usedBytes != int64(len(payload)) || reservedBytes != 0 {
		t.Fatalf("post-rename recovery failed: state=%s err=%v dataMatch=%v used=%d reserved=%d",
			gotState, err, bytes.Equal(data, payload), usedBytes, reservedBytes)
	}
}

func TestStorageTruncatedStagingRollsBackCleanly(t *testing.T) {
	mgr, store, database, _ := newStorageHarness(t, nil)
	spaceID := insertTestSpace(t, database, "send", "multi")
	ctx := context.WithValue(context.Background(), storage.CtxUploadAuthKey, storage.UploadAuth{
		ActorType:         "user",
		UserID:            testOwnerID,
		UserRole:          "owner",
		SpaceID:           spaceID,
		UploaderSessionID: "user:" + testOwnerID,
	})
	payload := bytes.Repeat([]byte("A"), 4096)
	up, err := store.NewUpload(ctx, handler.FileInfo{
		Size:     int64(len(payload)),
		MetaData: handler.MetaData{"filename": "trunc.bin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := up.WriteChunk(ctx, 0, bytes.NewReader(payload)); err != nil {
		t.Fatal(err)
	}

	// Simulate external truncation of staging file right before FinishUpload
	var stagingName string
	if err := database.Read.QueryRow(`SELECT staging_filename FROM upload_sessions LIMIT 1`).Scan(&stagingName); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(mgr.StagingPath(stagingName), 1024); err != nil {
		t.Fatal(err)
	}

	if err := up.FinishUpload(ctx); err == nil {
		t.Fatal("expected FinishUpload to reject truncated staging file without zero-padding")
	}
	var state string
	var reserved int64
	_ = database.Read.QueryRow(`SELECT state FROM files WHERE space_id = ?`, spaceID).Scan(&state)
	_ = database.Read.QueryRow(`SELECT reserved_bytes FROM spaces WHERE id = ?`, spaceID).Scan(&reserved)
	if state != "failed" || reserved != 0 {
		t.Fatalf("expected state=failed reserved=0 after truncated staging rollback, got state=%s reserved=%d", state, reserved)
	}
}

func TestStorageLeaseProtectsDeletingBlobFromGC(t *testing.T) {
	mgr, store, database, _ := newStorageHarness(t, nil)
	spaceID := insertTestSpace(t, database, "send", "multi")
	ctx := context.WithValue(context.Background(), storage.CtxUploadAuthKey, storage.UploadAuth{
		ActorType:         "user",
		UserID:            testOwnerID,
		UserRole:          "owner",
		SpaceID:           spaceID,
		UploaderSessionID: "user:" + testOwnerID,
	})
	up, err := store.NewUpload(ctx, handler.FileInfo{
		Size:     5,
		MetaData: handler.MetaData{"filename": "leased.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = up.WriteChunk(ctx, 0, bytes.NewReader([]byte("hello")))
	if err := up.FinishUpload(ctx); err != nil {
		t.Fatal(err)
	}

	var blobID, key string
	if err := database.Read.QueryRow(`SELECT blob_id, storage_key FROM blobs WHERE state = 'ready' LIMIT 1`).Scan(&blobID, &key); err != nil {
		t.Fatal(err)
	}

	// Mark file deleted & blob deleting, while an active download holds a lease
	mgr.Leases.Acquire(blobID)
	_ = database.WithWriteTx(ctx, func(tx *sql.Tx) error {
		_, _ = tx.Exec(`UPDATE files SET state = 'deleted', deleted_at = 1 WHERE space_id = ?`, spaceID)
		_, _ = tx.Exec(`UPDATE blobs SET ref_count = 0, state = 'deleting', delete_after = 0 WHERE blob_id = ?`, blobID)
		return nil
	})

	mgr.RunGCWithReport(ctx)
	if _, err := os.Stat(mgr.BlobPath(key)); err != nil {
		t.Fatalf("GC unlinked leased blob prematurely: %v", err)
	}

	// Release lease -> next GC physically removes blob and marks state='purged'
	mgr.Leases.Release(blobID)
	rep := mgr.RunGCWithReport(ctx)
	if rep.PurgedBlobs != 1 {
		t.Fatalf("expected 1 purged blob after lease release, got %+v", rep)
	}
	if _, err := os.Stat(mgr.BlobPath(key)); !os.IsNotExist(err) {
		t.Fatalf("expected blob to be unlinked after lease release, stat err=%v", err)
	}
}
