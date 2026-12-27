package db

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"sharefun/internal/sanitize"
)

//go:embed schema.sql
var initialSchemaSQL string

//go:embed migration_v2.sql
var migrationV2SQL string

//go:embed migration_v3.sql
var migrationV3SQL string

const currentSchemaVersion = 3

type DB struct {
	Write  *sql.DB
	Read   *sql.DB
	dbPath string
	mu     sync.Mutex // serializes BEGIN IMMEDIATE write txns cleanly in Go
}

func Open(metaDir, backupDir string) (*DB, error) {
	if err := os.MkdirAll(metaDir, 0o700); err != nil {
		return nil, fmt.Errorf("mkdir meta: %w", err)
	}
	dbPath := filepath.Join(metaDir, "sharefun.db")

	writeDSN := buildDSN(dbPath, false)
	wdb, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, fmt.Errorf("open write db: %w", err)
	}
	wdb.SetMaxOpenConns(1)
	wdb.SetMaxIdleConns(1)
	wdb.SetConnMaxLifetime(0)

	if err := wdb.Ping(); err != nil {
		_ = wdb.Close()
		return nil, fmt.Errorf("ping write db: %w", err)
	}

	// Verify DB integrity before applying migrations
	var qc string
	if err := wdb.QueryRow("PRAGMA quick_check").Scan(&qc); err != nil || qc != "ok" {
		_ = wdb.Close()
		return nil, fmt.Errorf("sqlite quick_check failed: %v (%s)", err, qc)
	}

	if err := runMigrations(wdb, dbPath, backupDir); err != nil {
		_ = wdb.Close()
		return nil, fmt.Errorf("migrations: %w", err)
	}

	readDSN := buildDSN(dbPath, true)
	rdb, err := sql.Open("sqlite", readDSN)
	if err != nil {
		_ = wdb.Close()
		return nil, fmt.Errorf("open read db: %w", err)
	}
	maxReads := runtime.NumCPU()
	if maxReads < 4 {
		maxReads = 4
	}
	rdb.SetMaxOpenConns(maxReads)
	rdb.SetMaxIdleConns(maxReads)
	rdb.SetConnMaxLifetime(0)

	if err := rdb.Ping(); err != nil {
		_ = rdb.Close()
		_ = wdb.Close()
		return nil, fmt.Errorf("ping read db: %w", err)
	}

	return &DB{Write: wdb, Read: rdb, dbPath: dbPath}, nil
}

func buildDSN(dbPath string, readOnly bool) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "temp_store(MEMORY)")
	q.Add("_pragma", "cache_size(-32768)")
	if readOnly {
		q.Add("_pragma", "query_only(1)")
		q.Set("mode", "ro")
	} else {
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "synchronous(NORMAL)")
		q.Add("_pragma", "wal_autocheckpoint(1000)")
		q.Set("mode", "rwc")
		q.Set("_txlock", "immediate")
	}
	return "file:" + filepath.ToSlash(dbPath) + "?" + q.Encode()
}

type migrationStep struct {
	version int
	sql     string
}

var migrations = []migrationStep{
	{version: 1, sql: initialSchemaSQL},
	{version: 2, sql: migrationV2SQL},
	{version: 3, sql: migrationV3SQL},
}

func preflightV3(wdb *sql.DB) error {
	type legacyAdmin struct {
		id        string
		username  string
		createdAt int64
	}
	var admins []legacyAdmin
	rows, err := wdb.Query(`SELECT id, username, created_at FROM admins ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return fmt.Errorf("preflight v3 query admins: %w", err)
	}
	for rows.Next() {
		var a legacyAdmin
		if err := rows.Scan(&a.id, &a.username, &a.createdAt); err == nil {
			admins = append(admins, a)
		}
	}
	rows.Close()

	var spaceCount int
	if err := wdb.QueryRow(`SELECT COUNT(*) FROM spaces`).Scan(&spaceCount); err != nil {
		return fmt.Errorf("preflight v3 query spaces: %w", err)
	}

	if len(admins) > 1 {
		var b strings.Builder
		fmt.Fprintf(&b, "[ShareFUN v3 Migration Preflight ABORTED]\n")
		fmt.Fprintf(&b, "Detected %d existing admin rows in schema v2 with %d existing spaces.\n", len(admins), spaceCount)
		fmt.Fprintf(&b, "Automatic v2->v3 upgrade cannot provably assign owner role or space ownership without risking wrong workspace assignment.\n")
		fmt.Fprintf(&b, "Existing admins:\n")
		for _, a := range admins {
			fmt.Fprintf(&b, "  - id=%s username=%s created_at=%d\n", a.id, a.username, a.createdAt)
		}
		fmt.Fprintf(&b, "Remediation: consolidate to a single owner account in v2 before upgrading to ShareFUN 1.1.\n")
		fmt.Fprintf(&b, "Database was NOT modified.\n")
		fmt.Fprint(os.Stderr, b.String())
		return fmt.Errorf("v3 preflight aborted: %d existing admins found (expected <= 1); database was not modified", len(admins))
	}
	if len(admins) == 0 && spaceCount > 0 {
		msg := fmt.Sprintf("[ShareFUN v3 Migration Preflight ABORTED]\nDetected 0 admin rows with %d existing spaces; cannot assign spaces.owner_id. Database was NOT modified.\n", spaceCount)
		fmt.Fprint(os.Stderr, msg)
		return fmt.Errorf("v3 preflight aborted: 0 admins with %d orphan spaces; database was not modified", spaceCount)
	}
	return nil
}

func runMigrations(wdb *sql.DB, dbPath, backupDir string) error {
	var hasMig int
	_ = wdb.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_migrations'`).Scan(&hasMig)
	current := 0
	if hasMig > 0 {
		_ = wdb.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current)
	}
	if current > currentSchemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d (refusing downgrade)", current, currentSchemaVersion)
	}
	if current == currentSchemaVersion {
		return nil
	}

	// Mandatory preflight check BEFORE creating snapshots or mutating a legacy database
	if current > 0 && current < 3 {
		if err := preflightV3(wdb); err != nil {
			return err
		}
	}

	// Mandatory pre-upgrade online snapshot before mutating an existing database
	if current > 0 && backupDir != "" {
		preDir := filepath.Join(backupDir, "pre-upgrade")
		if err := os.MkdirAll(preDir, 0o700); err != nil {
			return fmt.Errorf("create pre-upgrade backup dir: %w", err)
		}
		snap := filepath.Join(preDir, fmt.Sprintf("sharefun-v%02d-to-v%02d-%s.db", current, currentSchemaVersion, time.Now().UTC().Format("20060102T150405Z")))
		if _, err := wdb.Exec(fmt.Sprintf("VACUUM INTO '%s'", escapeSQLiteString(snap))); err != nil {
			return fmt.Errorf("mandatory pre-upgrade snapshot failed: %w", err)
		}
	}

	for _, step := range migrations {
		if step.version <= current {
			continue
		}
		tx, err := wdb.Begin()
		if err != nil {
			return fmt.Errorf("begin migration v%d: %w", step.version, err)
		}
		if _, err := tx.Exec(step.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration v%d: %w", step.version, err)
		}
		if step.version == 3 {
			// Canonical NFKC username normalization + strict post-v3 invariants inside tx
			type adm struct{ id, username string }
			var list []adm
			if r, qerr := tx.Query(`SELECT id, username FROM admins`); qerr == nil {
				for r.Next() {
					var a adm
					if r.Scan(&a.id, &a.username) == nil {
						list = append(list, a)
					}
				}
				r.Close()
			}
			for _, a := range list {
				norm := sanitize.NormalizeUsernameLookup(a.username)
				if _, err := tx.Exec(`UPDATE admins SET normalized_username = ? WHERE id = ?`, norm, a.id); err != nil {
					_ = tx.Rollback()
					return fmt.Errorf("normalize v3 admin username %s: %w", a.id, err)
				}
			}
			var missingOwner, missingNorm int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM spaces WHERE owner_id IS NULL OR owner_id = ''`).Scan(&missingOwner); err != nil || missingOwner > 0 {
				_ = tx.Rollback()
				return fmt.Errorf("v3 invariant failed: %d spaces missing owner_id (err=%v)", missingOwner, err)
			}
			if err := tx.QueryRow(`SELECT COUNT(*) FROM admins WHERE normalized_username = ''`).Scan(&missingNorm); err != nil || missingNorm > 0 {
				_ = tx.Rollback()
				return fmt.Errorf("v3 invariant failed: %d admins missing normalized_username (err=%v)", missingNorm, err)
			}
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO schema_migrations(version, applied_at) VALUES (?, ?)`, step.version, time.Now().Unix()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration v%d: %w", step.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration v%d: %w", step.version, err)
		}
		current = step.version
	}

	// Verify foreign key integrity post-migration
	fkRows, err := wdb.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("foreign_key_check: %w", err)
	}
	defer fkRows.Close()
	if fkRows.Next() {
		return fmt.Errorf("foreign_key_check reported constraint violations after migration")
	}
	return nil
}

// DBPath returns the filesystem path of sharefun.db.
func (d *DB) DBPath() string {
	return d.dbPath
}

// WithWriteTx executes fn inside a serialized BEGIN IMMEDIATE SQLite transaction.
// Never perform slow disk/network I/O inside fn.
func (d *DB) WithWriteTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	d.mu.Lock()
	defer d.mu.Unlock()

	sqlTx, err := d.Write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(sqlTx); err != nil {
		_ = sqlTx.Rollback()
		return err
	}
	return sqlTx.Commit()
}

// Close gracefully checkpoints WAL and closes read then write pools.
func (d *DB) Close() error {
	if d.Read != nil {
		_ = d.Read.Close()
	}
	if d.Write != nil {
		_, _ = d.Write.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
		return d.Write.Close()
	}
	return nil
}

// DBFileSize returns the current size of sharefun.db + WAL on disk.
func (d *DB) DBFileSize() int64 {
	var total int64
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if st, err := os.Stat(d.dbPath + suffix); err == nil {
			total += st.Size()
		}
	}
	return total
}

// BackupOnline creates a transactionally consistent single-file snapshot via VACUUM INTO + integrity check.
func (d *DB) BackupOnline(ctx context.Context, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return err
	}
	tmpPath := destPath + ".tmp." + strconv.FormatInt(time.Now().UnixNano(), 10)
	_ = os.Remove(tmpPath)

	if _, err := d.Write.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escapeSQLiteString(tmpPath))); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("vacuum into: %w", err)
	}

	// Verify backup integrity
	checkDB, err := sql.Open("sqlite", buildDSN(tmpPath, true))
	if err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	var res string
	err = checkDB.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&res)
	_ = checkDB.Close()
	if err != nil || res != "ok" {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("backup integrity check failed: %v (%s)", err, res)
	}

	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// CheckpointWAL triggers a passive WAL checkpoint when WAL grows large.
func (d *DB) CheckpointWAL() {
	if st, err := os.Stat(d.dbPath + "-wal"); err == nil && st.Size() > 64*1024*1024 {
		_, _ = d.Write.Exec("PRAGMA wal_checkpoint(PASSIVE)")
	}
}

func escapeSQLiteString(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\'' {
			out = append(out, '\'', '\'')
		} else {
			out = append(out, s[i])
		}
	}
	return string(out)
}

// OpenForVerification skips writable handles and all migrations.
func OpenForVerification(metaDir string) (*sql.DB, error) {
	return sql.Open("sqlite", buildDSN(filepath.Join(metaDir, "sharefun.db"), true))
}
