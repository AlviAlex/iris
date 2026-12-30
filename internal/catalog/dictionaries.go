package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"iris/internal/manifest"
	"time"
)

const OpDictRegister JournalOpType = "DICT_REGISTER"

// DictionaryRecord stores immutable dictionary provenance metadata in SQLite.
type DictionaryRecord struct {
	ID                string    `json:"id"`
	Version           string    `json:"version"`
	Format            string    `json:"format"`
	SHA256            string    `json:"sha256"`
	SizeBytes         int64     `json:"size_bytes"`
	StorageKey        string    `json:"storage_key"`
	MinDecoderVersion string    `json:"min_decoder_version"`
	CreatedAt         time.Time `json:"created_at"`
}

// ToDep converts a DictionaryRecord to a manifest DictionaryDep entry.
func (d DictionaryRecord) ToDep() manifest.DictionaryDep {
	return manifest.DictionaryDep{
		ID:                d.ID,
		Version:           d.Version,
		SHA256:            d.SHA256,
		StorageKey:        d.StorageKey,
		MinDecoderVersion: d.MinDecoderVersion,
	}
}

// RegisterDictionary commits an immutable compression dictionary record and appends a journal entry.
func (s *Store) RegisterDictionary(ctx context.Context, d DictionaryRecord) error {
	if d.ID == "" || d.Version == "" || d.SHA256 == "" || d.StorageKey == "" {
		return fmt.Errorf("dictionary id, version, sha256, and storage_key are required")
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now().UTC()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin register dictionary tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO dictionaries (
			id, version, format, sha256, size_bytes, storage_key, min_decoder_version, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`,
		d.ID,
		d.Version,
		d.Format,
		d.SHA256,
		d.SizeBytes,
		d.StorageKey,
		d.MinDecoderVersion,
		d.CreatedAt.Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("insert dictionary: %w", err)
	}

	detailsBytes, _ := json.Marshal(map[string]any{
		"version": d.Version,
		"format":  d.Format,
		"sha256":  d.SHA256,
	})
	if err := appendJournalTx(ctx, tx, OpDictRegister, "", d.ID, 0, d.StorageKey, string(detailsBytes), d.CreatedAt); err != nil {
		return err
	}

	return tx.Commit()
}

// GetDictionary fetches an immutable dictionary record by ID.
func (s *Store) GetDictionary(ctx context.Context, id string) (DictionaryRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, version, format, sha256, size_bytes, storage_key, min_decoder_version, created_at
		FROM dictionaries WHERE id = ?
	`, id)
	return scanDictionary(row)
}

// GetLatestDictionaryForFormat returns the most recently registered immutable dictionary for format, or nil if none exists.
func (s *Store) GetLatestDictionaryForFormat(ctx context.Context, format string) (*DictionaryRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, version, format, sha256, size_bytes, storage_key, min_decoder_version, created_at
		FROM dictionaries WHERE format = ?
		ORDER BY created_at DESC LIMIT 1
	`, format)
	rec, err := scanDictionary(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

func scanDictionary(row *sql.Row) (DictionaryRecord, error) {
	var rec DictionaryRecord
	var createdStr string
	if err := row.Scan(
		&rec.ID, &rec.Version, &rec.Format, &rec.SHA256, &rec.SizeBytes,
		&rec.StorageKey, &rec.MinDecoderVersion, &createdStr,
	); err != nil {
		return DictionaryRecord{}, err
	}
	t, _ := time.Parse(time.RFC3339Nano, createdStr)
	rec.CreatedAt = t
	return rec, nil
}
