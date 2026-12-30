package catalog

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Backup writes a consistent, standalone SQLite snapshot using VACUUM INTO
// and commits it atomically at destPath.
func (s *Store) Backup(ctx context.Context, destPath string) error {
	if destPath == "" {
		return fmt.Errorf("backup destination path cannot be empty")
	}
	absDest, err := filepath.Abs(destPath)
	if err != nil {
		return fmt.Errorf("resolve backup path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absDest), 0o755); err != nil {
		return fmt.Errorf("create backup dir: %w", err)
	}

	tmpPath := absDest + ".bak.tmp"
	_ = os.Remove(tmpPath)
	defer func() { _ = os.Remove(tmpPath) }()

	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", tmpPath); err != nil {
		return fmt.Errorf("sqlite VACUUM INTO backup: %w", err)
	}
	if err := VerifyDatabaseFile(ctx, tmpPath); err != nil {
		return fmt.Errorf("verify generated backup: %w", err)
	}
	if err := os.Rename(tmpPath, absDest); err != nil {
		return fmt.Errorf("commit backup file: %w", err)
	}
	return nil
}

// VerifyDatabaseFile opens a SQLite file read-only and verifies integrity_check,
// foreign_key_check, and presence of canonical catalog tables.
func VerifyDatabaseFile(ctx context.Context, dbPath string) error {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return fmt.Errorf("open db %q for verification: %w", dbPath, err)
	}
	defer db.Close()

	var integrityRes string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check;").Scan(&integrityRes); err != nil {
		return fmt.Errorf("integrity_check query: %w", err)
	}
	if integrityRes != "ok" {
		return fmt.Errorf("integrity_check failed: %s", integrityRes)
	}

	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON;"); err != nil {
		return err
	}
	fkRows, err := db.QueryContext(ctx, "PRAGMA foreign_key_check;")
	if err != nil {
		return fmt.Errorf("foreign_key_check query: %w", err)
	}
	defer fkRows.Close()
	if fkRows.Next() {
		return fmt.Errorf("foreign_key_check detected orphaned references")
	}
	if err := fkRows.Err(); err != nil {
		return err
	}

	for _, tbl := range []string{"logical_objects", "representations", "optimization_jobs"} {
		ok, err := tableExists(db, tbl)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("missing canonical catalog table %q", tbl)
		}
	}
	return nil
}

// RestoreFromBackup validates backupPath and atomically replaces targetPath with it.
func RestoreFromBackup(ctx context.Context, backupPath, targetPath string) error {
	if backupPath == "" || targetPath == "" {
		return fmt.Errorf("backupPath and targetPath are required")
	}
	if err := VerifyDatabaseFile(ctx, backupPath); err != nil {
		return fmt.Errorf("invalid backup file: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return fmt.Errorf("create restore dir: %w", err)
	}

	src, err := os.Open(backupPath)
	if err != nil {
		return fmt.Errorf("open backup %q: %w", backupPath, err)
	}
	defer src.Close()

	tmpFile, err := os.CreateTemp(filepath.Dir(targetPath), ".restore-*.db.tmp")
	if err != nil {
		return fmt.Errorf("create restore temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmpFile, src); err != nil {
		return fmt.Errorf("copy backup to temp: %w", err)
	}
	if err := tmpFile.Sync(); err != nil {
		return fmt.Errorf("sync restored temp: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close restored temp: %w", err)
	}

	// Remove stale WAL/SHM sidecars for targetPath before swapping in the standalone snapshot.
	_ = os.Remove(targetPath + "-wal")
	_ = os.Remove(targetPath + "-shm")

	if err := os.Rename(tmpPath, targetPath); err != nil {
		return fmt.Errorf("commit restored database: %w", err)
	}
	cleanup = false

	return VerifyDatabaseFile(ctx, targetPath)
}

