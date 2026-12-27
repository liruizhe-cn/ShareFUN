package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"sharefun/internal/api"
	"sharefun/internal/config"
	"sharefun/internal/crypto"
	"sharefun/internal/db"
	"sharefun/internal/sanitize"
	"sharefun/internal/storage"
)

var (
	version = "2.0.0"
	commit  = "dev"
)

func main() {
	if len(os.Args) < 2 {
		runServe()
		return
	}
	switch os.Args[1] {
	case "serve":
		runServe()
	case "healthcheck":
		runHealthcheck(os.Args[2:])
	case "backup":
		runBackup(os.Args[2:])
	case "gc-lock":
		runGCLock(os.Args[2:])
	case "backup-manifest":
		runBackupManifest(os.Args[2:])
	case "verify-restore":
		runVerifyRestore(os.Args[2:])
	case "sanitize-restored-auth", "post-restore-harden":
		runSanitizeRestoredAuth(os.Args[2:])
	case "reset-password":
		runResetPassword(os.Args[2:])
	case "disable-2fa":
		runDisable2FA(os.Args[2:])
	case "version":
		fmt.Printf("ShareFUN %s (%s)\n", version, commit)
	default:
		fmt.Fprintf(os.Stderr, "Unknown command: %s\nUsage: sharefun [serve|healthcheck|backup|gc-lock|backup-manifest|verify-restore|sanitize-restored-auth|reset-password|disable-2fa|version]\n", os.Args[1])
		os.Exit(2)
	}
}

func makeLogger(levelStr string) *slog.Logger {
	var lvl slog.Level
	switch levelStr {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: lvl,
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if a.Value.Kind() == slog.KindString {
				return slog.String(a.Key, crypto.RedactTokens(a.Value.String()))
			}
			return a
		},
	}))
}

func runServe() {
	cfg := config.Load()
	logger := makeLogger(cfg.LogLevel)

	metaDir := filepath.Join(cfg.DataDir, "meta")
	backupDir := filepath.Join(cfg.DataDir, "backups")

	keyBox, err := crypto.OpenInstanceKey(metaDir)
	if err != nil {
		logger.Error("failed to initialize instance key", "err", err)
		os.Exit(1)
	}

	database, err := db.Open(metaDir, backupDir)
	if err != nil {
		logger.Error("failed to open database", "err", err)
		os.Exit(1)
	}
	defer database.Close()

	storeMgr, err := storage.NewManager(cfg, database, logger)
	if err != nil {
		logger.Error("failed to initialize storage manager", "err", err)
		os.Exit(1)
	}

	if err := storeMgr.StartupReconcile(context.Background()); err != nil {
		logger.Error("startup reconciliation failed", "err", err)
		os.Exit(1)
	}
	logger.Info("startup reconciliation complete")

	srv, err := api.NewServer(cfg, database, storeMgr, keyBox, logger, version)
	if err != nil {
		logger.Error("failed to initialize server", "err", err)
		os.Exit(1)
	}

	// Periodic background GC
	gcCtx, gcCancel := context.WithCancel(context.Background())
	defer gcCancel()
	go func() {
		interval := 5 * time.Minute
		if cfg.Env == "test" {
			interval = 1 * time.Second
		}
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-gcCtx.Done():
				return
			case <-t.C:
				rep := storeMgr.RunGCWithReport(gcCtx)
				if rep.CleanedItems > 0 || rep.FailedUnlinks > 0 {
					logger.Info("periodic gc complete",
						"cleaned", rep.CleanedItems,
						"reclaimed_bytes", rep.ReclaimedBytes,
						"failed_unlinks", rep.FailedUnlinks,
					)
				}
			}
		}
	}()

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		logger.Info("ShareFUN server listening", "addr", cfg.ListenAddr, "version", version, "data_dir", storeMgr.RootDir)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server error", "err", err)
			os.Exit(1)
		}
	}()

	sig := <-sigCh
	logger.Info("shutting down gracefully", "signal", sig.String())
	gcCancel()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Warn("graceful shutdown timed out", "err", err)
	}
	logger.Info("ShareFUN stopped cleanly")
}

func runHealthcheck(args []string) {
	fs := flag.NewFlagSet("healthcheck", flag.ExitOnError)
	target := fs.String("url", "http://127.0.0.1:18090/api/ready", "readiness url")
	timeout := fs.Duration("timeout", 3*time.Second, "timeout")
	_ = fs.Parse(args)

	client := &http.Client{Timeout: *timeout}
	resp, err := client.Get(*target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "healthcheck unhealthy: HTTP %d\n", resp.StatusCode)
		os.Exit(1)
	}
}

func runBackup(args []string) {
	fs := flag.NewFlagSet("backup", flag.ExitOnError)
	outPath := fs.String("out", "", "destination backup sqlite path")
	_ = fs.Parse(args)

	cfg := config.Load()
	database, err := db.Open(filepath.Join(cfg.DataDir, "meta"), filepath.Join(cfg.DataDir, "backups"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "open db: %v\n", err)
		os.Exit(1)
	}
	defer database.Close()

	dest := *outPath
	if dest == "" {
		dest = filepath.Join(cfg.DataDir, "backups", "auto", fmt.Sprintf("sharefun-%s.db", time.Now().UTC().Format("20060102T150405Z")))
	}
	if err := database.BackupOnline(context.Background(), dest); err != nil {
		fmt.Fprintf(os.Stderr, "backup failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Backup written and verified: %s\n", dest)
}

func runGCLock(args []string) {
	fs := flag.NewFlagSet("gc-lock", flag.ExitOnError)
	acquire := fs.Bool("acquire", false, "acquire gc_blob_purge_pause lock")
	release := fs.Bool("release", false, "release gc_blob_purge_pause lock")
	ttl := fs.Int64("ttl", 3600, "lock TTL in seconds")
	holder := fs.String("holder", fmt.Sprintf("cli-%d", os.Getpid()), "lock holder identifier")
	_ = fs.Parse(args)

	if *acquire == *release {
		fmt.Fprintln(os.Stderr, "specify exactly one of --acquire or --release")
		os.Exit(2)
	}
	cfg := config.Load()
	database, err := db.Open(filepath.Join(cfg.DataDir, "meta"), filepath.Join(cfg.DataDir, "backups"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "open db: %v\n", err)
		os.Exit(1)
	}
	defer database.Close()

	err = database.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		if *acquire {
			exp := time.Now().Unix() + *ttl
			_, err := tx.Exec(`
				INSERT INTO system_locks (lock_name, holder_id, expires_at) VALUES ('gc_blob_purge_pause', ?, ?)
				ON CONFLICT(lock_name) DO UPDATE SET holder_id = excluded.holder_id, expires_at = excluded.expires_at`, *holder, exp)
			return err
		}
		_, err := tx.Exec(`DELETE FROM system_locks WHERE lock_name = 'gc_blob_purge_pause'`)
		return err
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "gc-lock failed: %v\n", err)
		os.Exit(1)
	}
	if *acquire {
		fmt.Printf("GC purge lock acquired (holder=%s ttl=%ds)\n", *holder, *ttl)
	} else {
		fmt.Println("GC purge lock released")
	}
}

func runBackupManifest(args []string) {
	fs := flag.NewFlagSet("backup-manifest", flag.ExitOnError)
	outPath := fs.String("out", "", "destination manifest JSON path (default stdout)")
	_ = fs.Parse(args)

	cfg := config.Load()
	database, err := db.Open(filepath.Join(cfg.DataDir, "meta"), filepath.Join(cfg.DataDir, "backups"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "open db: %v\n", err)
		os.Exit(1)
	}
	defer database.Close()

	type blobEntry struct {
		BlobID     string `json:"blob_id"`
		StorageKey string `json:"storage_key"`
		SizeBytes  int64  `json:"size_bytes"`
		SHA256     string `json:"sha256"`
		RefCount   int    `json:"ref_count"`
	}
	rows, err := database.Read.Query(`SELECT blob_id, storage_key, size_bytes, sha256, ref_count FROM blobs WHERE state = 'ready' ORDER BY blob_id ASC`)
	if err != nil {
		fmt.Fprintf(os.Stderr, "query blobs: %v\n", err)
		os.Exit(1)
	}
	defer rows.Close()

	var blobs []blobEntry
	var totalBytes int64
	for rows.Next() {
		var b blobEntry
		if err := rows.Scan(&b.BlobID, &b.StorageKey, &b.SizeBytes, &b.SHA256, &b.RefCount); err == nil {
			blobs = append(blobs, b)
			totalBytes += b.SizeBytes
		}
	}

	var schemaVer int
	_ = database.Read.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&schemaVer)
	var ownerCount, memberActive, memberPending, memberSuspended int
	_ = database.Read.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN role = 'owner' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN role = 'member' AND status = 'active' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN role = 'member' AND status = 'pending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN role = 'member' AND status = 'suspended' THEN 1 ELSE 0 END), 0)
		FROM admins`).Scan(&ownerCount, &memberActive, &memberPending, &memberSuspended)

	manifest := map[string]any{
		"version":        version,
		"schema_version": schemaVer,
		"generated_at":   time.Now().UTC().Format(time.RFC3339),
		"accounts_summary": map[string]int{
			"owners":            ownerCount,
			"members_active":    memberActive,
			"members_pending":   memberPending,
			"members_suspended": memberSuspended,
		},
		"blob_count":  len(blobs),
		"total_bytes": totalBytes,
		"blobs":       blobs,
	}
	b, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshal manifest: %v\n", err)
		os.Exit(1)
	}
	if *outPath == "" {
		fmt.Println(string(b))
		return
	}
	if err := os.WriteFile(*outPath, b, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "write manifest: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Backup manifest written (%d blobs, %d bytes): %s\n", len(blobs), totalBytes, *outPath)
}

func runVerifyRestore(args []string) {
	fs := flag.NewFlagSet("verify-restore", flag.ExitOnError)
	skipHash := fs.Bool("skip-hash", false, "skip full SHA-256 verification (check existence and size only)")
	_ = fs.Parse(args)

	cfg := config.Load()
	metaDir := filepath.Join(cfg.DataDir, "meta")
	blobsDir := filepath.Join(cfg.DataDir, "storage", "blobs")

	database, err := db.OpenForVerification(metaDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: open db: %v\n", err)
		os.Exit(1)
	}
	defer database.Close()

	// 1. SQLite integrity_check + foreign_key_check
	var ic string
	if err := database.QueryRow(`PRAGMA integrity_check`).Scan(&ic); err != nil || ic != "ok" {
		fmt.Fprintf(os.Stderr, "FAIL: sqlite integrity_check: %v (%s)\n", err, ic)
		os.Exit(1)
	}
	fkRows, err := database.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: foreign_key_check: %v\n", err)
		os.Exit(1)
	}
	if fkRows.Next() {
		fkRows.Close()
		fmt.Fprintln(os.Stderr, "FAIL: foreign_key_check found broken references")
		os.Exit(1)
	}
	fkRows.Close()

	// 1b. ShareFUN 1.1 v3 workspace ownership & account invariants
	var missingOwner, missingNorm, dupNorm, ownerCnt int
	if err := database.QueryRow(`SELECT COUNT(*) FROM spaces WHERE owner_id IS NULL OR owner_id = ''`).Scan(&missingOwner); err != nil || missingOwner > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: %d spaces missing owner_id (err=%v)\n", missingOwner, err)
		os.Exit(1)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM admins WHERE normalized_username IS NULL OR normalized_username = ''`).Scan(&missingNorm); err != nil || missingNorm > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: %d admins missing normalized_username (err=%v)\n", missingNorm, err)
		os.Exit(1)
	}
	if err := database.QueryRow(`SELECT COUNT(*) FROM (SELECT normalized_username FROM admins GROUP BY normalized_username HAVING COUNT(*) > 1)`).Scan(&dupNorm); err != nil || dupNorm > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: duplicate normalized_username rows detected (%d)\n", dupNorm)
		os.Exit(1)
	}
	_ = database.QueryRow(`SELECT COUNT(*) FROM admins WHERE role = 'owner'`).Scan(&ownerCnt)
	var totalAdmins int
	_ = database.QueryRow(`SELECT COUNT(*) FROM admins`).Scan(&totalAdmins)
	if totalAdmins > 0 && ownerCnt == 0 {
		fmt.Fprintln(os.Stderr, "FAIL: admins table has rows but zero owner accounts")
		os.Exit(1)
	}

	// 2. Verify .instance.key exists and decrypts ALL space_tokens + admin TOTP secrets
	keyPath := filepath.Join(metaDir, ".instance.key")
	if _, err := os.Stat(keyPath); err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: missing .instance.key at %s\n", keyPath)
		os.Exit(1)
	}
	keyBox, err := crypto.LoadKeyBox(metaDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: load .instance.key: %v\n", err)
		os.Exit(1)
	}

	var tokenCount, totpCount int
	tRows, err := database.Query(`SELECT id, token_ciphertext FROM space_tokens`)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: query space_tokens: %v\n", err)
		os.Exit(1)
	}
	for tRows.Next() {
		var id, ct string
		if err := tRows.Scan(&id, &ct); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		} else {
			if _, decErr := keyBox.DecryptString(ct); decErr != nil {
				tRows.Close()
				fmt.Fprintf(os.Stderr, "FAIL: cannot decrypt space_token %s with .instance.key: %v\n", id, decErr)
				os.Exit(1)
			}
			tokenCount++
		}
	}
	if err := tRows.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tRows.Close()

	aRows, err := database.Query(`SELECT username, totp_secret_enc FROM admins WHERE totp_secret_enc IS NOT NULL AND totp_secret_enc != ''`)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	{
		for aRows.Next() {
			var u, ct string
			if err := aRows.Scan(&u, &ct); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			} else {
				if _, decErr := keyBox.DecryptString(ct); decErr != nil {
					aRows.Close()
					fmt.Fprintf(os.Stderr, "FAIL: cannot decrypt TOTP secret for %s: %v\n", u, decErr)
					os.Exit(1)
				}
				totpCount++
			}
		}
		if err := aRows.Err(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		aRows.Close()
	}

	// 3. Verify every ready blob exists on disk with exact size AND SHA-256
	bRows, err := database.Query(`SELECT blob_id, storage_key, size_bytes, sha256 FROM blobs WHERE state = 'ready'`)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: query blobs: %v\n", err)
		os.Exit(1)
	}
	var blobCount int
	var totalBytes int64
	for bRows.Next() {
		var bid, key, wantSHA string
		var wantSize int64
		if err := bRows.Scan(&bid, &key, &wantSize, &wantSHA); err != nil {
			continue
		}
		p := filepath.Join(blobsDir, filepath.FromSlash(key))
		st, err := os.Stat(p)
		if err != nil {
			bRows.Close()
			fmt.Fprintf(os.Stderr, "FAIL: missing ready blob %s (%s): %v\n", bid, p, err)
			os.Exit(1)
		}
		if st.Size() != wantSize {
			bRows.Close()
			fmt.Fprintf(os.Stderr, "FAIL: blob %s size mismatch: disk=%d db=%d\n", bid, st.Size(), wantSize)
			os.Exit(1)
		}
		if !*skipHash && wantSHA != "" {
			f, err := os.Open(p)
			if err != nil {
				bRows.Close()
				fmt.Fprintf(os.Stderr, "FAIL: open blob %s: %v\n", bid, err)
				os.Exit(1)
			}
			h := sha256.New()
			_, cerr := io.Copy(h, f)
			_ = f.Close()
			if cerr != nil {
				bRows.Close()
				fmt.Fprintf(os.Stderr, "FAIL: hash blob %s: %v\n", bid, cerr)
				os.Exit(1)
			}
			gotSHA := hex.EncodeToString(h.Sum(nil))
			if gotSHA != wantSHA {
				bRows.Close()
				fmt.Fprintf(os.Stderr, "FAIL: blob %s SHA-256 mismatch: disk=%s db=%s\n", bid, gotSHA, wantSHA)
				os.Exit(1)
			}
		}
		blobCount++
		totalBytes += wantSize
	}
	if err := bRows.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	bRows.Close()

	fmt.Printf("OK: verify-restore passed (integrity=ok, fk=ok, v3_invariants=ok, tokens=%d, totp=%d, blobs=%d, bytes=%d)\n",
		tokenCount, totpCount, blobCount, totalBytes)
}

// runSanitizeRestoredAuth invalidates all persisted sessions and unconsumed invites in a restored database
// so restoring an older snapshot never resurrects revoked sessions or stale one-time invite links.
func runSanitizeRestoredAuth(args []string) {
	fs := flag.NewFlagSet("sanitize-restored-auth", flag.ExitOnError)
	_ = fs.Parse(args)

	cfg := config.Load()
	database, err := db.Open(filepath.Join(cfg.DataDir, "meta"), filepath.Join(cfg.DataDir, "backups"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: open db: %v\n", err)
		os.Exit(1)
	}
	defer database.Close()

	now := time.Now().Unix()
	var clearedAdminSess, clearedGuestSess, revokedInvites int64
	err = database.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE admins SET session_version = session_version + 1, updated_at = ?`, now); err != nil {
			return err
		}
		if res, err := tx.Exec(`DELETE FROM admin_sessions`); err == nil {
			clearedAdminSess, _ = res.RowsAffected()
		}
		if res, err := tx.Exec(`DELETE FROM guest_sessions`); err == nil {
			clearedGuestSess, _ = res.RowsAffected()
		}
		if res, err := tx.Exec(`UPDATE user_invites SET revoked_at = ? WHERE consumed_at IS NULL AND revoked_at IS NULL`, now); err == nil {
			revokedInvites, _ = res.RowsAffected()
		}
		_, _ = tx.Exec(`INSERT INTO audit_events (id, event_type, actor, actor_id, target_type, target_id, space_id, outcome, detail, created_at) VALUES (?, 'RESTORE_AUTH_SANITIZED', 'cli', 'cli', 'system', 'auth', '', 'ok', 'revoked restored sessions and open invites', ?)`, crypto.NewID(), now)
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: sanitize-restored-auth: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("OK: sanitize-restored-auth complete (admin_sessions=%d, guest_sessions=%d, open_invites_revoked=%d)\n",
		clearedAdminSess, clearedGuestSess, revokedInvites)
}

func runResetPassword(args []string) {
	fs := flag.NewFlagSet("reset-password", flag.ExitOnError)
	username := fs.String("username", "", "admin username")
	fromStdin := fs.Bool("password-stdin", false, "read new password from stdin")
	_ = fs.Parse(args)

	if strings.TrimSpace(*username) == "" {
		fmt.Fprintln(os.Stderr, "--username is required")
		os.Exit(2)
	}

	var pw string
	if *fromStdin {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			fmt.Fprintf(os.Stderr, "read stdin: %v\n", err)
			os.Exit(1)
		}
		pw = strings.TrimRight(line, "\r\n")
	} else {
		fmt.Print("New password (min 8 chars): ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		if err != nil {
			fmt.Fprintf(os.Stderr, "read password: %v\n", err)
			os.Exit(1)
		}
		pw = string(b)
	}
	if len(pw) < 8 || len(pw) > 128 {
		fmt.Fprintln(os.Stderr, "password must be 8-128 characters")
		os.Exit(2)
	}

	cfg := config.Load()
	database, err := db.Open(filepath.Join(cfg.DataDir, "meta"), filepath.Join(cfg.DataDir, "backups"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "open db: %v\n", err)
		os.Exit(1)
	}
	defer database.Close()

	hash, err := crypto.HashPassword(context.Background(), pw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hash password: %v\n", err)
		os.Exit(1)
	}
	now := time.Now().Unix()
	normUser := sanitize.NormalizeUsernameLookup(*username)
	err = database.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		var adminID string
		if err := tx.QueryRow(`SELECT id FROM admins WHERE normalized_username = ? OR username = ? LIMIT 1`, normUser, strings.TrimSpace(*username)).Scan(&adminID); err != nil {
			return fmt.Errorf("admin user %q not found", *username)
		}
		if _, err := tx.Exec(`UPDATE admins SET password_hash = ?, session_version = session_version + 1, updated_at = ? WHERE id = ?`, hash, now, adminID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM admin_sessions WHERE admin_id = ?`, adminID); err != nil {
			return err
		}
		_, _ = tx.Exec(`UPDATE user_invites SET revoked_at = ? WHERE user_id = ? AND purpose = 'reset_password' AND consumed_at IS NULL AND revoked_at IS NULL`, now, adminID)
		_, _ = tx.Exec(`INSERT INTO audit_events (id, event_type, actor, actor_id, target_type, target_id, space_id, outcome, detail, created_at) VALUES (?, 'ADMIN_CLI_PASSWORD_RESET', ?, 'cli', 'user', ?, '', 'ok', 'cli reset-password', ?)`, crypto.NewID(), *username, adminID, now)
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "reset failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Password updated for %q and all existing admin sessions revoked.\n", *username)
}

func runDisable2FA(args []string) {
	fs := flag.NewFlagSet("disable-2fa", flag.ExitOnError)
	username := fs.String("username", "", "admin username")
	_ = fs.Parse(args)

	if strings.TrimSpace(*username) == "" {
		fmt.Fprintln(os.Stderr, "--username is required")
		os.Exit(2)
	}

	cfg := config.Load()
	database, err := db.Open(filepath.Join(cfg.DataDir, "meta"), filepath.Join(cfg.DataDir, "backups"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "open db: %v\n", err)
		os.Exit(1)
	}
	defer database.Close()

	now := time.Now().Unix()
	normUser := sanitize.NormalizeUsernameLookup(*username)
	err = database.WithWriteTx(context.Background(), func(tx *sql.Tx) error {
		var adminID string
		if err := tx.QueryRow(`SELECT id FROM admins WHERE normalized_username = ? OR username = ? LIMIT 1`, normUser, strings.TrimSpace(*username)).Scan(&adminID); err != nil {
			return fmt.Errorf("admin user %q not found", *username)
		}
		if _, err := tx.Exec(`UPDATE admins SET totp_enabled = 0, totp_secret_enc = NULL, session_version = session_version + 1, updated_at = ? WHERE id = ?`, now, adminID); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM admin_sessions WHERE admin_id = ?`, adminID); err != nil {
			return err
		}
		_, _ = tx.Exec(`INSERT INTO audit_events (id, event_type, actor, actor_id, target_type, target_id, space_id, outcome, detail, created_at) VALUES (?, 'ADMIN_CLI_2FA_DISABLED', ?, 'cli', 'user', ?, '', 'ok', 'cli disable-2fa', ?)`, crypto.NewID(), *username, adminID, now)
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "disable-2fa failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("2FA disabled for %q and all existing admin sessions revoked.\n", *username)
}
