package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"iris/internal/manifest"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound           = errors.New("catalog record not found")
	ErrDuplicateKey       = errors.New("logical key already exists")
	ErrInvalidState       = errors.New("invalid representation state transition")
	ErrGenerationMismatch = errors.New("stale object generation (CAS mismatch)")
)

// Store manages durable metadata for logical objects and physical representations in SQLite.
type Store struct {
	db     *sql.DB
	dbPath string
}

// Open opens (or creates) the SQLite catalog database at dbPath and applies schema migrations.
func Open(dbPath string) (*Store, error) {
	if dbPath == "" {
		return nil, fmt.Errorf("sqlite dbPath cannot be empty")
	}
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("create sqlite directory: %w", err)
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dbPath, err)
	}

	// SQLite handles concurrent writers best with single writer connection + WAL mode.
	db.SetMaxOpenConns(1)

	if err := configurePragmas(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &Store{db: db, dbPath: dbPath}, nil
}

// Close closes the underlying SQLite database handle.
func (s *Store) Close() error {
	return s.db.Close()
}

// HealthCheck verifies the SQLite catalog responds to queries.
func (s *Store) HealthCheck(ctx context.Context) error {
	var one int
	if err := s.db.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
		return fmt.Errorf("sqlite health check failed: %w", err)
	}
	return nil
}

// ExecRawForTest exposes raw SQL execution strictly for database constraint testing.
func (s *Store) ExecRawForTest(ctx context.Context, query string, args ...any) error {
	_, err := s.db.ExecContext(ctx, query, args...)
	return err
}

func configurePragmas(db *sql.DB) error {
	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA busy_timeout = 5000;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			return fmt.Errorf("apply sqlite pragma %q: %w", p, err)
		}
	}
	return nil
}

func migrate(db *sql.DB) error {
	// Check if upgrading a pre-M3 database lacking logical_objects.generation.
	hasLogicalObjects, err := tableExists(db, "logical_objects")
	if err != nil {
		return err
	}
	if hasLogicalObjects {
		hasGen, err := columnExists(db, "logical_objects", "generation")
		if err != nil {
			return err
		}
		if !hasGen {
			if err := upgradePreM3Schema(db); err != nil {
				return err
			}
		}
	}

	const schema = `
	CREATE TABLE IF NOT EXISTS logical_objects (
		id TEXT PRIMARY KEY,
		logical_key TEXT NOT NULL UNIQUE,
		original_filename TEXT NOT NULL,
		content_type TEXT NOT NULL,
		detected_format TEXT NOT NULL DEFAULT '',
		detected_category TEXT NOT NULL DEFAULT '',
		generation INTEGER NOT NULL DEFAULT 1 CHECK (generation >= 1),
		active_representation_id TEXT,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		FOREIGN KEY (active_representation_id, id) REFERENCES representations(id, logical_object_id)
	);

	CREATE TABLE IF NOT EXISTS representations (
		id TEXT PRIMARY KEY,
		logical_object_id TEXT NOT NULL REFERENCES logical_objects(id) ON DELETE CASCADE,
		engine TEXT NOT NULL,
		codec TEXT NOT NULL,
		codec_version TEXT NOT NULL,
		encoder_params_json TEXT NOT NULL,
		original_size INTEGER NOT NULL CHECK (original_size >= 0),
		stored_size INTEGER NOT NULL CHECK (stored_size >= 0),
		original_sha256 TEXT NOT NULL,
		stored_sha256 TEXT NOT NULL,
		reconstructed_sha256 TEXT NOT NULL,
		state TEXT NOT NULL CHECK (state IN ('pending','verifying','active','superseded','retired','failed')),
		physical_object_key TEXT NOT NULL,
		manifest_key TEXT NOT NULL,
		created_at TEXT NOT NULL,
		UNIQUE (id, logical_object_id)
	);

	CREATE INDEX IF NOT EXISTS idx_representations_logical_object
		ON representations(logical_object_id);

	CREATE UNIQUE INDEX IF NOT EXISTS idx_one_active_representation_per_object
		ON representations(logical_object_id)
		WHERE state = 'active';

	CREATE TABLE IF NOT EXISTS optimization_jobs (
		id TEXT PRIMARY KEY,
		logical_object_id TEXT NOT NULL REFERENCES logical_objects(id) ON DELETE CASCADE,
		state TEXT NOT NULL CHECK (state IN ('pending','running','completed','skipped','failed','cancelled')),
		priority INTEGER NOT NULL DEFAULT 50,
		requested_level TEXT NOT NULL DEFAULT '',
		attempt_count INTEGER NOT NULL DEFAULT 0,
		max_attempts INTEGER NOT NULL DEFAULT 3,
		lease_owner TEXT NOT NULL DEFAULT '',
		lease_expiry TEXT NOT NULL DEFAULT '',
		expected_object_generation TEXT NOT NULL DEFAULT '',
		expected_generation INTEGER NOT NULL DEFAULT 0,
		fencing_token INTEGER NOT NULL DEFAULT 0,
		decision_json TEXT NOT NULL DEFAULT '',
		error_details TEXT NOT NULL DEFAULT '',
		next_run_at TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_jobs_pending_schedule
		ON optimization_jobs(state, priority DESC, next_run_at ASC);
	CREATE INDEX IF NOT EXISTS idx_jobs_logical_object
		ON optimization_jobs(logical_object_id, created_at DESC);

	CREATE TABLE IF NOT EXISTS operation_journal (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		op_id TEXT NOT NULL UNIQUE,
		op_type TEXT NOT NULL CHECK (op_type IN ('UPLOAD_COMMIT','CANDIDATE_ACTIVATE','REP_RETIRE','OBJECT_DELETE','GC_DELETE','QUARANTINE','DICT_REGISTER')),
		logical_object_id TEXT NOT NULL,
		representation_id TEXT NOT NULL DEFAULT '',
		generation INTEGER NOT NULL DEFAULT 0,
		physical_object_key TEXT NOT NULL DEFAULT '',
		details_json TEXT NOT NULL DEFAULT '',
		committed_at TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_journal_object_seq
		ON operation_journal(logical_object_id, seq DESC);

	CREATE TABLE IF NOT EXISTS read_leases (
		lease_id TEXT PRIMARY KEY,
		representation_id TEXT NOT NULL,
		logical_object_id TEXT NOT NULL,
		physical_object_key TEXT NOT NULL,
		holder TEXT NOT NULL,
		acquired_at TEXT NOT NULL,
		expires_at TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_read_leases_key_exp
		ON read_leases(physical_object_key, expires_at);

	CREATE TABLE IF NOT EXISTS pending_deletions (
		physical_key TEXT PRIMARY KEY,
		representation_id TEXT NOT NULL DEFAULT '',
		logical_object_id TEXT NOT NULL DEFAULT '',
		eligible_after TEXT NOT NULL,
		created_at TEXT NOT NULL
	);

	-- Protect physical representation identity from being overwritten in place.
	CREATE TRIGGER IF NOT EXISTS trg_rep_immutable_identity
	BEFORE UPDATE ON representations
	FOR EACH ROW
	WHEN NEW.id != OLD.id
		OR NEW.logical_object_id != OLD.logical_object_id
		OR NEW.physical_object_key != OLD.physical_object_key
		OR NEW.original_sha256 != OLD.original_sha256
		OR NEW.original_size != OLD.original_size
	BEGIN
		SELECT RAISE(ABORT, 'physical representation identity is immutable');
	END;

	-- Enforce valid representation state machine transitions.
	CREATE TRIGGER IF NOT EXISTS trg_rep_valid_state_transition
	BEFORE UPDATE OF state ON representations
	FOR EACH ROW
	WHEN NEW.state != OLD.state AND NOT (
		(OLD.state = 'pending' AND NEW.state IN ('verifying', 'active', 'failed')) OR
		(OLD.state = 'verifying' AND NEW.state IN ('active', 'failed')) OR
		(OLD.state = 'active' AND NEW.state IN ('superseded', 'retired')) OR
		(OLD.state = 'superseded' AND NEW.state = 'retired')
	)
	BEGIN
		SELECT RAISE(ABORT, 'invalid representation state transition');
	END;

	-- Prove active_representation_id points to an active representation of the same logical object.
	CREATE TRIGGER IF NOT EXISTS trg_active_pointer_must_be_active
	BEFORE UPDATE OF active_representation_id ON logical_objects
	FOR EACH ROW
	WHEN NEW.active_representation_id IS NOT NULL AND NOT EXISTS (
		SELECT 1 FROM representations
		WHERE id = NEW.active_representation_id
		  AND logical_object_id = NEW.id
		  AND state = 'active'
	)
	BEGIN
		SELECT RAISE(ABORT, 'active_representation_id must reference an active representation of the same object');
	END;

	CREATE TABLE IF NOT EXISTS dictionaries (
		id TEXT PRIMARY KEY,
		version TEXT NOT NULL,
		format TEXT NOT NULL,
		sha256 TEXT NOT NULL,
		size_bytes INTEGER NOT NULL CHECK (size_bytes > 0),
		storage_key TEXT NOT NULL UNIQUE,
		min_decoder_version TEXT NOT NULL,
		created_at TEXT NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_dictionaries_format
		ON dictionaries(format, created_at DESC);

	CREATE TRIGGER IF NOT EXISTS trg_dictionaries_immutable_update
	BEFORE UPDATE ON dictionaries
	BEGIN
		SELECT RAISE(ABORT, 'dictionaries are immutable');
	END;

	CREATE TRIGGER IF NOT EXISTS trg_dictionaries_immutable_delete
	BEFORE DELETE ON dictionaries
	BEGIN
		SELECT RAISE(ABORT, 'dictionaries cannot be deleted while registered');
	END;
	`
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("apply catalog schema: %w", err)
	}

	alterStmts := []string{
		"ALTER TABLE optimization_jobs ADD COLUMN expected_generation INTEGER NOT NULL DEFAULT 0;",
	}
	for _, stmt := range alterStmts {
		if _, err := db.Exec(stmt); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return fmt.Errorf("migrate column (%s): %w", stmt, err)
		}
	}

	return nil
}

func upgradePreM3Schema(db *sql.DB) error {
	if _, err := db.Exec("PRAGMA foreign_keys = OFF;"); err != nil {
		return err
	}
	defer func() { _, _ = db.Exec("PRAGMA foreign_keys = ON;") }()

	const upgradeSQL = `
	BEGIN IMMEDIATE;
	CREATE TABLE logical_objects_m3 (
		id TEXT PRIMARY KEY,
		logical_key TEXT NOT NULL UNIQUE,
		original_filename TEXT NOT NULL,
		content_type TEXT NOT NULL,
		detected_format TEXT NOT NULL DEFAULT '',
		detected_category TEXT NOT NULL DEFAULT '',
		generation INTEGER NOT NULL DEFAULT 1 CHECK (generation >= 1),
		active_representation_id TEXT,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		FOREIGN KEY (active_representation_id, id) REFERENCES representations(id, logical_object_id)
	);
	INSERT INTO logical_objects_m3 (
		id, logical_key, original_filename, content_type,
		detected_format, detected_category, generation, active_representation_id,
		created_at, updated_at
	)
	SELECT id, logical_key, original_filename, content_type,
		COALESCE(detected_format, ''), COALESCE(detected_category, ''), 1, active_representation_id,
		created_at, updated_at
	FROM logical_objects;

	CREATE TABLE representations_m3 (
		id TEXT PRIMARY KEY,
		logical_object_id TEXT NOT NULL REFERENCES logical_objects(id) ON DELETE CASCADE,
		engine TEXT NOT NULL,
		codec TEXT NOT NULL,
		codec_version TEXT NOT NULL,
		encoder_params_json TEXT NOT NULL,
		original_size INTEGER NOT NULL CHECK (original_size >= 0),
		stored_size INTEGER NOT NULL CHECK (stored_size >= 0),
		original_sha256 TEXT NOT NULL,
		stored_sha256 TEXT NOT NULL,
		reconstructed_sha256 TEXT NOT NULL,
		state TEXT NOT NULL CHECK (state IN ('pending','verifying','active','superseded','retired','failed')),
		physical_object_key TEXT NOT NULL,
		manifest_key TEXT NOT NULL,
		created_at TEXT NOT NULL,
		UNIQUE (id, logical_object_id)
	);
	INSERT INTO representations_m3 SELECT * FROM representations;

	DROP TABLE representations;
	DROP TABLE logical_objects;
	ALTER TABLE logical_objects_m3 RENAME TO logical_objects;
	ALTER TABLE representations_m3 RENAME TO representations;
	COMMIT;
	`
	if _, err := db.Exec(upgradeSQL); err != nil {
		_, _ = db.Exec("ROLLBACK;")
		return fmt.Errorf("upgrade pre-M3 schema: %w", err)
	}
	return nil
}

func tableExists(db *sql.DB, name string) (bool, error) {
	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&count)
	return count > 0, err
}

func columnExists(db *sql.DB, table, column string) (bool, error) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s);", table))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var colName, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &colName, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if colName == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// CommitIdentityObject atomically inserts a new LogicalObject (generation=1) and its active identity Representation.
func (s *Store) CommitIdentityObject(ctx context.Context, obj manifest.LogicalObject, rep manifest.Representation) error {
	_, err := s.commitIdentityObject(ctx, obj, rep, false)
	return err
}

// UpsertIdentityObject atomically inserts a LogicalObject or replaces an existing one sharing the same logical_key,
// returning any physical/manifest object keys from the replaced object for post-commit storage cleanup.
func (s *Store) UpsertIdentityObject(ctx context.Context, obj manifest.LogicalObject, rep manifest.Representation) ([]string, error) {
	return s.commitIdentityObject(ctx, obj, rep, true)
}

func (s *Store) commitIdentityObject(ctx context.Context, obj manifest.LogicalObject, rep manifest.Representation, replaceExisting bool) ([]string, error) {
	if obj.ID == "" || rep.ID == "" {
		return nil, fmt.Errorf("object ID and representation ID are required")
	}
	if obj.LogicalKey == "" {
		return nil, fmt.Errorf("logical key is required")
	}
	if rep.LogicalObjectID != obj.ID {
		return nil, fmt.Errorf("representation logical_object_id mismatch")
	}
	if rep.State != manifest.StateActive {
		return nil, fmt.Errorf("%w: identity commit must be active, got %q", ErrInvalidState, rep.State)
	}

	paramsJSON, err := json.Marshal(rep.EncoderParameters)
	if err != nil {
		return nil, fmt.Errorf("marshal encoder parameters: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin commit tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var staleKeys []string
	var existingID string
	err = tx.QueryRowContext(ctx, "SELECT id FROM logical_objects WHERE logical_key = ?", obj.LogicalKey).Scan(&existingID)
	if err == nil {
		if !replaceExisting {
			return nil, fmt.Errorf("%w: %s", ErrDuplicateKey, obj.LogicalKey)
		}
		staleKeys, err = deleteObjectTx(ctx, tx, existingID)
		if err != nil {
			return nil, fmt.Errorf("replace existing logical object %s: %w", existingID, err)
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("check logical key uniqueness: %w", err)
	}

	createdStr := obj.CreatedAt.UTC().Format(time.RFC3339Nano)
	updatedStr := obj.UpdatedAt.UTC().Format(time.RFC3339Nano)
	repCreatedStr := rep.CreatedAt.UTC().Format(time.RFC3339Nano)

	_, err = tx.ExecContext(ctx, `
		INSERT INTO logical_objects (
			id, logical_key, original_filename, content_type,
			detected_format, detected_category, generation, active_representation_id,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, 1, NULL, ?, ?)`,
		obj.ID, obj.LogicalKey, obj.OriginalFilename, obj.ContentType,
		obj.DetectedFormat, obj.DetectedCategory, createdStr, updatedStr,
	)
	if err != nil {
		return nil, fmt.Errorf("insert logical object: %w", err)
	}

	_, err = tx.ExecContext(ctx, `
		INSERT INTO representations (
			id, logical_object_id, engine, codec, codec_version, encoder_params_json,
			original_size, stored_size, original_sha256, stored_sha256, reconstructed_sha256,
			state, physical_object_key, manifest_key, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rep.ID, rep.LogicalObjectID, rep.Engine, rep.Codec, rep.CodecVersion, string(paramsJSON),
		rep.OriginalSize, rep.StoredSize, rep.OriginalSHA256, rep.StoredSHA256, rep.ReconstructedSHA256,
		string(rep.State), rep.PhysicalObjectKey, rep.ManifestKey, repCreatedStr,
	)
	if err != nil {
		return nil, fmt.Errorf("insert identity representation: %w", err)
	}

	_, err = tx.ExecContext(ctx, `
		UPDATE logical_objects SET active_representation_id = ? WHERE id = ?`,
		rep.ID, obj.ID,
	)
	if err != nil {
		return nil, fmt.Errorf("activate identity representation pointer: %w", err)
	}

	if err := appendJournalTx(ctx, tx, OpUploadCommit, obj.ID, rep.ID, 1, rep.PhysicalObjectKey, "", obj.CreatedAt); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit identity object tx: %w", err)
	}
	return staleKeys, nil
}

// DeleteObject removes a logical object, its representations, and its jobs atomically,
// returning all associated physical and manifest keys for ObjectStore cleanup.
func (s *Store) DeleteObject(ctx context.Context, objectID string) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin delete tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	keys, err := deleteObjectTx(ctx, tx, objectID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit delete tx: %w", err)
	}
	return keys, nil
}

func deleteObjectTx(ctx context.Context, tx *sql.Tx, objectID string) ([]string, error) {
	var exists string
	if err := tx.QueryRowContext(ctx, "SELECT id FROM logical_objects WHERE id = ?", objectID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: object %s", ErrNotFound, objectID)
		}
		return nil, err
	}

	rows, err := tx.QueryContext(ctx, "SELECT physical_object_key, manifest_key FROM representations WHERE logical_object_id = ?", objectID)
	if err != nil {
		return nil, fmt.Errorf("collect keys for %s: %w", objectID, err)
	}
	var keys []string
	for rows.Next() {
		var physKey, manKey string
		if err := rows.Scan(&physKey, &manKey); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if physKey != "" {
			keys = append(keys, physKey)
		}
		if manKey != "" {
			keys = append(keys, manKey)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Clear composite FK pointer first so cascading deletes on representations succeed cleanly.
	if _, err := tx.ExecContext(ctx, "UPDATE logical_objects SET active_representation_id = NULL WHERE id = ?", objectID); err != nil {
		return nil, fmt.Errorf("clear active pointer for %s: %w", objectID, err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM logical_objects WHERE id = ?", objectID); err != nil {
		return nil, fmt.Errorf("delete logical object %s: %w", objectID, err)
	}
	if err := appendJournalTx(ctx, tx, OpObjectDelete, objectID, "", 0, "", "", time.Now().UTC()); err != nil {
		return nil, err
	}
	return keys, nil
}

// ActivateCandidateRepresentation atomically supersedes the currently active representation,
// promotes the verified candidate representation to active, and increments logical_objects.generation.
func (s *Store) ActivateCandidateRepresentation(ctx context.Context, candidate manifest.Representation) error {
	return s.ActivateCandidateWithCAS(ctx, 0, candidate)
}

// ActivateCandidateWithCAS promotes a verified candidate using optimistic generation compare-and-swap
// when expectedGeneration > 0.
func (s *Store) ActivateCandidateWithCAS(ctx context.Context, expectedGeneration int64, candidate manifest.Representation) error {
	if candidate.ID == "" || candidate.LogicalObjectID == "" {
		return fmt.Errorf("candidate representation ID and logical_object_id are required")
	}
	if candidate.State != manifest.StateActive {
		return fmt.Errorf("%w: activated candidate must have state 'active', got %q", ErrInvalidState, candidate.State)
	}

	paramsJSON, err := json.Marshal(candidate.EncoderParameters)
	if err != nil {
		return fmt.Errorf("marshal candidate parameters: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin activate tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var currentGen int64
	if err := tx.QueryRowContext(ctx, "SELECT generation FROM logical_objects WHERE id = ?", candidate.LogicalObjectID).Scan(&currentGen); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: object %s", ErrNotFound, candidate.LogicalObjectID)
		}
		return fmt.Errorf("verify logical object: %w", err)
	}
	if expectedGeneration > 0 && currentGen != expectedGeneration {
		return fmt.Errorf("%w: got generation %d, expected %d", ErrGenerationMismatch, currentGen, expectedGeneration)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE representations SET state = 'superseded'
		WHERE logical_object_id = ? AND state = 'active'`,
		candidate.LogicalObjectID,
	); err != nil {
		return fmt.Errorf("supersede previous active representation: %w", err)
	}

	repCreatedStr := candidate.CreatedAt.UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO representations (
			id, logical_object_id, engine, codec, codec_version, encoder_params_json,
			original_size, stored_size, original_sha256, stored_sha256, reconstructed_sha256,
			state, physical_object_key, manifest_key, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		candidate.ID, candidate.LogicalObjectID, candidate.Engine, candidate.Codec, candidate.CodecVersion, string(paramsJSON),
		candidate.OriginalSize, candidate.StoredSize, candidate.OriginalSHA256, candidate.StoredSHA256, candidate.ReconstructedSHA256,
		string(manifest.StateActive), candidate.PhysicalObjectKey, candidate.ManifestKey, repCreatedStr,
	); err != nil {
		return fmt.Errorf("insert active candidate representation: %w", err)
	}

	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := tx.ExecContext(ctx, `
		UPDATE logical_objects
		SET active_representation_id = ?, generation = generation + 1, updated_at = ?
		WHERE id = ? AND generation = ?`,
		candidate.ID, nowStr, candidate.LogicalObjectID, currentGen,
	)
	if err != nil {
		return fmt.Errorf("update active representation pointer: %w", err)
	}
	if rows, _ := res.RowsAffected(); rows != 1 {
		return fmt.Errorf("%w: concurrent generation update on %s", ErrGenerationMismatch, candidate.LogicalObjectID)
	}

	if err := appendJournalTx(ctx, tx, OpCandidateActivate, candidate.LogicalObjectID, candidate.ID, currentGen+1, candidate.PhysicalObjectKey, "", time.Now().UTC()); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit activation tx: %w", err)
	}
	return nil
}

// RecordFailedCandidate persists a rejected/failed optimization attempt without altering the active pointer.
func (s *Store) RecordFailedCandidate(ctx context.Context, candidate manifest.Representation) error {
	paramsJSON, err := json.Marshal(candidate.EncoderParameters)
	if err != nil {
		return fmt.Errorf("marshal candidate parameters: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO representations (
			id, logical_object_id, engine, codec, codec_version, encoder_params_json,
			original_size, stored_size, original_sha256, stored_sha256, reconstructed_sha256,
			state, physical_object_key, manifest_key, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'failed', ?, ?, ?)`,
		candidate.ID, candidate.LogicalObjectID, candidate.Engine, candidate.Codec, candidate.CodecVersion, string(paramsJSON),
		candidate.OriginalSize, candidate.StoredSize, candidate.OriginalSHA256, candidate.StoredSHA256, candidate.ReconstructedSHA256,
		candidate.PhysicalObjectKey, candidate.ManifestKey, candidate.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("record failed candidate: %w", err)
	}
	return nil
}

// GetObjectWithActive fetches a LogicalObject by ID along with its active Representation.
func (s *Store) GetObjectWithActive(ctx context.Context, objectID string) (manifest.ObjectSummary, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT
			o.id, o.logical_key, o.original_filename, o.content_type,
			o.detected_format, o.detected_category, o.generation, o.active_representation_id, o.created_at, o.updated_at,
			r.id, r.logical_object_id, r.engine, r.codec, r.codec_version, r.encoder_params_json,
			r.original_size, r.stored_size, r.original_sha256, r.stored_sha256, r.reconstructed_sha256,
			r.state, r.physical_object_key, r.manifest_key, r.created_at
		FROM logical_objects o
		JOIN representations r ON r.id = o.active_representation_id
		WHERE o.id = ?`, objectID)

	summary, err := scanObjectSummary(row)
	if errors.Is(err, sql.ErrNoRows) {
		return manifest.ObjectSummary{}, fmt.Errorf("%w: object %s", ErrNotFound, objectID)
	}
	if err != nil {
		return manifest.ObjectSummary{}, fmt.Errorf("get object %s: %w", objectID, err)
	}
	return summary, nil
}

// GetObjectByLogicalKey fetches a LogicalObject and its active Representation by unique logical_key.
func (s *Store) GetObjectByLogicalKey(ctx context.Context, logicalKey string) (manifest.ObjectSummary, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT
			o.id, o.logical_key, o.original_filename, o.content_type,
			o.detected_format, o.detected_category, o.generation, o.active_representation_id, o.created_at, o.updated_at,
			r.id, r.logical_object_id, r.engine, r.codec, r.codec_version, r.encoder_params_json,
			r.original_size, r.stored_size, r.original_sha256, r.stored_sha256, r.reconstructed_sha256,
			r.state, r.physical_object_key, r.manifest_key, r.created_at
		FROM logical_objects o
		JOIN representations r ON r.id = o.active_representation_id
		WHERE o.logical_key = ?`, logicalKey)

	summary, err := scanObjectSummary(row)
	if errors.Is(err, sql.ErrNoRows) {
		return manifest.ObjectSummary{}, fmt.Errorf("%w: logical_key %s", ErrNotFound, logicalKey)
	}
	if err != nil {
		return manifest.ObjectSummary{}, fmt.Errorf("get logical_key %s: %w", logicalKey, err)
	}
	return summary, nil
}

// ListObjects returns all stored logical objects paired with their active representations, newest first.
func (s *Store) ListObjects(ctx context.Context) ([]manifest.ObjectSummary, error) {
	return s.ListObjectsFiltered(ctx, "", "")
}

// ListObjectsFiltered returns stored logical objects filtered by optional logical_key prefix and detected_format.
func (s *Store) ListObjectsFiltered(ctx context.Context, keyPrefix, format string) ([]manifest.ObjectSummary, error) {
	var clauses []string
	var args []any
	if keyPrefix != "" {
		clauses = append(clauses, "o.logical_key LIKE ? ESCAPE '\\'")
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(keyPrefix)
		args = append(args, escaped+"%")
	}
	if format != "" {
		clauses = append(clauses, "o.detected_format = ?")
		args = append(args, format)
	}
	where := ""
	if len(clauses) > 0 {
		where = "WHERE " + strings.Join(clauses, " AND ")
	}

	query := fmt.Sprintf(`
		SELECT
			o.id, o.logical_key, o.original_filename, o.content_type,
			o.detected_format, o.detected_category, o.generation, o.active_representation_id, o.created_at, o.updated_at,
			r.id, r.logical_object_id, r.engine, r.codec, r.codec_version, r.encoder_params_json,
			r.original_size, r.stored_size, r.original_sha256, r.stored_sha256, r.reconstructed_sha256,
			r.state, r.physical_object_key, r.manifest_key, r.created_at
		FROM logical_objects o
		JOIN representations r ON r.id = o.active_representation_id
		%s
		ORDER BY o.created_at DESC`, where)

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list objects: %w", err)
	}
	defer rows.Close()

	var result []manifest.ObjectSummary
	for rows.Next() {
		summary, err := scanObjectSummary(rows)
		if err != nil {
			return nil, fmt.Errorf("scan listed object: %w", err)
		}
		result = append(result, summary)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate listed objects: %w", err)
	}
	return result, nil
}

// ListRepresentations returns every representation recorded for a logical object.
func (s *Store) ListRepresentations(ctx context.Context, objectID string) ([]manifest.Representation, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT
			id, logical_object_id, engine, codec, codec_version, encoder_params_json,
			original_size, stored_size, original_sha256, stored_sha256, reconstructed_sha256,
			state, physical_object_key, manifest_key, created_at
		FROM representations
		WHERE logical_object_id = ?
		ORDER BY created_at DESC`, objectID)
	if err != nil {
		return nil, fmt.Errorf("list representations for %s: %w", objectID, err)
	}
	defer rows.Close()

	var reps []manifest.Representation
	for rows.Next() {
		var rep manifest.Representation
		var paramsJSON, stateStr, createdStr string
		if err := rows.Scan(
			&rep.ID, &rep.LogicalObjectID, &rep.Engine, &rep.Codec, &rep.CodecVersion, &paramsJSON,
			&rep.OriginalSize, &rep.StoredSize, &rep.OriginalSHA256, &rep.StoredSHA256, &rep.ReconstructedSHA256,
			&stateStr, &rep.PhysicalObjectKey, &rep.ManifestKey, &createdStr,
		); err != nil {
			return nil, fmt.Errorf("scan representation: %w", err)
		}
		rep.State = manifest.RepresentationState(stateStr)
		if paramsJSON != "" && paramsJSON != "null" {
			_ = json.Unmarshal([]byte(paramsJSON), &rep.EncoderParameters)
		}
		if t, err := time.Parse(time.RFC3339Nano, createdStr); err == nil {
			rep.CreatedAt = t
		}
		reps = append(reps, rep)
	}
	return reps, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanObjectSummary(rs rowScanner) (manifest.ObjectSummary, error) {
	var obj manifest.LogicalObject
	var rep manifest.Representation
	var activeRepID sql.NullString
	var objCreated, objUpdated, paramsJSON, stateStr, repCreated string

	err := rs.Scan(
		&obj.ID, &obj.LogicalKey, &obj.OriginalFilename, &obj.ContentType,
		&obj.DetectedFormat, &obj.DetectedCategory, &obj.Generation, &activeRepID, &objCreated, &objUpdated,
		&rep.ID, &rep.LogicalObjectID, &rep.Engine, &rep.Codec, &rep.CodecVersion, &paramsJSON,
		&rep.OriginalSize, &rep.StoredSize, &rep.OriginalSHA256, &rep.StoredSHA256, &rep.ReconstructedSHA256,
		&stateStr, &rep.PhysicalObjectKey, &rep.ManifestKey, &repCreated,
	)
	if err != nil {
		return manifest.ObjectSummary{}, err
	}

	obj.ActiveRepresentationID = activeRepID.String
	obj.CreatedAt, _ = time.Parse(time.RFC3339Nano, objCreated)
	obj.UpdatedAt, _ = time.Parse(time.RFC3339Nano, objUpdated)

	rep.State = manifest.RepresentationState(stateStr)
	if paramsJSON != "" && paramsJSON != "null" {
		_ = json.Unmarshal([]byte(paramsJSON), &rep.EncoderParameters)
	}
	rep.CreatedAt, _ = time.Parse(time.RFC3339Nano, repCreated)

	return manifest.ObjectSummary{
		LogicalObject:        obj,
		ActiveRepresentation: &rep,
	}, nil
}

// FindReusableRepresentationByOriginalSHA returns an existing verified non-failed representation matching
// origSHA and origSize (preferring an active non-identity representation, or verified identity), if any exists.
func (s *Store) FindReusableRepresentationByOriginalSHA(ctx context.Context, origSHA string, origSize int64) (*manifest.Representation, error) {
	if origSHA == "" || origSize <= 0 {
		return nil, nil
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT
			id, logical_object_id, engine, codec, codec_version, encoder_params_json,
			original_size, stored_size, original_sha256, stored_sha256, reconstructed_sha256,
			state, physical_object_key, manifest_key, created_at
		FROM representations
		WHERE original_sha256 = ?
		  AND original_size = ?
		  AND state IN ('active', 'superseded')
		ORDER BY CASE WHEN state = 'active' AND engine != 'identity' THEN 0 WHEN state = 'active' THEN 1 ELSE 2 END,
		         stored_size ASC
		LIMIT 1`,
		origSHA, origSize,
	)
	var rep manifest.Representation
	var paramsJSON, stateStr, repCreated string
	err := row.Scan(
		&rep.ID, &rep.LogicalObjectID, &rep.Engine, &rep.Codec, &rep.CodecVersion, &paramsJSON,
		&rep.OriginalSize, &rep.StoredSize, &rep.OriginalSHA256, &rep.StoredSHA256, &rep.ReconstructedSHA256,
		&stateStr, &rep.PhysicalObjectKey, &rep.ManifestKey, &repCreated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rep.State = manifest.RepresentationState(stateStr)
	if paramsJSON != "" && paramsJSON != "null" {
		_ = json.Unmarshal([]byte(paramsJSON), &rep.EncoderParameters)
	}
	rep.CreatedAt, _ = time.Parse(time.RFC3339Nano, repCreated)
	return &rep, nil
}
