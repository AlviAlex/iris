package catalog

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"iris/internal/manifest"
	"time"
)

// JournalOpType identifies durable catalog mutation events.
type JournalOpType string

const (
	OpUploadCommit      JournalOpType = "UPLOAD_COMMIT"
	OpCandidateActivate JournalOpType = "CANDIDATE_ACTIVATE"
	OpRepRetire         JournalOpType = "REP_RETIRE"
	OpObjectDelete      JournalOpType = "OBJECT_DELETE"
	OpGCDelete          JournalOpType = "GC_DELETE"
	OpQuarantine        JournalOpType = "QUARANTINE"
)

// JournalEntry represents one committed operation in operation_journal.
type JournalEntry struct {
	Seq               int64         `json:"seq"`
	OpID              string        `json:"op_id"`
	OpType            JournalOpType `json:"op_type"`
	LogicalObjectID   string        `json:"logical_object_id"`
	RepresentationID  string        `json:"representation_id,omitempty"`
	Generation        int64         `json:"generation,omitempty"`
	PhysicalObjectKey string        `json:"physical_object_key,omitempty"`
	DetailsJSON       string        `json:"details_json,omitempty"`
	CommittedAt       time.Time     `json:"committed_at"`
}

// ReadLease protects a physical object key from premature deletion while a read is active.
type ReadLease struct {
	LeaseID           string    `json:"lease_id"`
	RepresentationID  string    `json:"representation_id"`
	LogicalObjectID   string    `json:"logical_object_id"`
	PhysicalObjectKey string    `json:"physical_object_key"`
	Holder            string    `json:"holder"`
	AcquiredAt        time.Time `json:"acquired_at"`
	ExpiresAt         time.Time `json:"expires_at"`
}

// PendingDeletion tracks retired/deleted keys awaiting safe GC once active read leases expire.
type PendingDeletion struct {
	PhysicalKey      string    `json:"physical_key"`
	RepresentationID string    `json:"representation_id"`
	LogicalObjectID  string    `json:"logical_object_id"`
	EligibleAfter    time.Time `json:"eligible_after"`
	CreatedAt        time.Time `json:"created_at"`
}

func newRandomHexID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func appendJournalTx(ctx context.Context, tx *sql.Tx, opType JournalOpType, objectID, repID string, gen int64, physKey, detailsJSON string, ts time.Time) error {
	opID := newRandomHexID()
	_, err := tx.ExecContext(ctx, `
		INSERT INTO operation_journal (
			op_id, op_type, logical_object_id, representation_id,
			generation, physical_object_key, details_json, committed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		opID, string(opType), objectID, repID, gen, physKey, detailsJSON, ts.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("append operation journal (%s): %w", opType, err)
	}
	return nil
}

// AppendJournal writes an operation journal entry standalone (e.g., quarantine or GC audit).
func (s *Store) AppendJournal(ctx context.Context, opType JournalOpType, objectID, repID string, gen int64, physKey, detailsJSON string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO operation_journal (
			op_id, op_type, logical_object_id, representation_id,
			generation, physical_object_key, details_json, committed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		newRandomHexID(), string(opType), objectID, repID, gen, physKey, detailsJSON, time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

// ListJournal returns recent operation journal entries, newest first.
func (s *Store) ListJournal(ctx context.Context, limit int) ([]JournalEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT seq, op_id, op_type, logical_object_id, representation_id, generation, physical_object_key, details_json, committed_at
		FROM operation_journal
		ORDER BY seq DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []JournalEntry
	for rows.Next() {
		var e JournalEntry
		var opStr, tsStr string
		if err := rows.Scan(&e.Seq, &e.OpID, &opStr, &e.LogicalObjectID, &e.RepresentationID, &e.Generation, &e.PhysicalObjectKey, &e.DetailsJSON, &tsStr); err != nil {
			return nil, err
		}
		e.OpType = JournalOpType(opStr)
		e.CommittedAt, _ = time.Parse(time.RFC3339Nano, tsStr)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ListJournalByObject returns journal entries for a specific logical object in chronological order.
func (s *Store) ListJournalByObject(ctx context.Context, objectID string) ([]JournalEntry, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT seq, op_id, op_type, logical_object_id, representation_id, generation, physical_object_key, details_json, committed_at
		FROM operation_journal
		WHERE logical_object_id = ?
		ORDER BY seq ASC`, objectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []JournalEntry
	for rows.Next() {
		var e JournalEntry
		var opStr, tsStr string
		if err := rows.Scan(&e.Seq, &e.OpID, &opStr, &e.LogicalObjectID, &e.RepresentationID, &e.Generation, &e.PhysicalObjectKey, &e.DetailsJSON, &tsStr); err != nil {
			return nil, err
		}
		e.OpType = JournalOpType(opStr)
		e.CommittedAt, _ = time.Parse(time.RFC3339Nano, tsStr)
		out = append(out, e)
	}
	return out, rows.Err()
}

// AcquireReadLease creates a bounded-TTL read lease protecting physicalKey from premature GC/deletion.
func (s *Store) AcquireReadLease(ctx context.Context, repID, objectID, physicalKey, holder string, ttl time.Duration) (ReadLease, error) {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	now := time.Now().UTC()
	lease := ReadLease{
		LeaseID:           newRandomHexID(),
		RepresentationID:  repID,
		LogicalObjectID:   objectID,
		PhysicalObjectKey: physicalKey,
		Holder:            holder,
		AcquiredAt:        now,
		ExpiresAt:         now.Add(ttl),
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO read_leases (
			lease_id, representation_id, logical_object_id, physical_object_key, holder, acquired_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		lease.LeaseID, lease.RepresentationID, lease.LogicalObjectID, lease.PhysicalObjectKey,
		lease.Holder, lease.AcquiredAt.Format(time.RFC3339Nano), lease.ExpiresAt.Format(time.RFC3339Nano),
	)
	if err != nil {
		return ReadLease{}, fmt.Errorf("acquire read lease: %w", err)
	}
	return lease, nil
}

// ReleaseReadLease releases a previously acquired read lease.
func (s *Store) ReleaseReadLease(ctx context.Context, leaseID string) error {
	if leaseID == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM read_leases WHERE lease_id = ?", leaseID)
	return err
}

// HasActiveReadLeaseForKey returns true if any unexpired read lease protects physicalKey.
func (s *Store) HasActiveReadLeaseForKey(ctx context.Context, physicalKey string) (bool, error) {
	var count int
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM read_leases
		WHERE physical_object_key = ? AND expires_at > ?`,
		physicalKey, nowStr,
	).Scan(&count)
	return count > 0, err
}

// PurgeExpiredReadLeases removes read leases whose TTL has elapsed.
func (s *Store) PurgeExpiredReadLeases(ctx context.Context) (int64, error) {
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, "DELETE FROM read_leases WHERE expires_at <= ?", nowStr)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// EnqueuePendingDeletion records a physical key for safe deferred deletion once active read leases release.
func (s *Store) EnqueuePendingDeletion(ctx context.Context, physicalKey, repID, objectID string, eligibleAfter time.Time) error {
	if physicalKey == "" {
		return nil
	}
	if eligibleAfter.IsZero() {
		eligibleAfter = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO pending_deletions (physical_key, representation_id, logical_object_id, eligible_after, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		physicalKey, repID, objectID,
		eligibleAfter.UTC().Format(time.RFC3339Nano),
		time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

// ListEligiblePendingDeletions returns pending deletions whose grace window has elapsed and have no active read lease.
func (s *Store) ListEligiblePendingDeletions(ctx context.Context) ([]PendingDeletion, error) {
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	rows, err := s.db.QueryContext(ctx, `
		SELECT p.physical_key, p.representation_id, p.logical_object_id, p.eligible_after, p.created_at
		FROM pending_deletions p
		WHERE p.eligible_after <= ?
		  AND NOT EXISTS (
			SELECT 1 FROM read_leases r
			WHERE r.physical_object_key = p.physical_key AND r.expires_at > ?
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM representations rep
			WHERE (rep.physical_object_key = p.physical_key OR rep.manifest_key = p.physical_key)
			  AND rep.state IN ('pending', 'verifying', 'active', 'superseded')
		  )`,
		nowStr, nowStr,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PendingDeletion
	for rows.Next() {
		var d PendingDeletion
		var eligStr, createdStr string
		if err := rows.Scan(&d.PhysicalKey, &d.RepresentationID, &d.LogicalObjectID, &eligStr, &createdStr); err != nil {
			return nil, err
		}
		d.EligibleAfter, _ = time.Parse(time.RFC3339Nano, eligStr)
		d.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
		out = append(out, d)
	}
	return out, rows.Err()
}

// MarkPendingDeletionCompleted removes physicalKey from pending_deletions and appends a GC_DELETE journal entry.
func (s *Store) MarkPendingDeletionCompleted(ctx context.Context, d PendingDeletion) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "DELETE FROM pending_deletions WHERE physical_key = ?", d.PhysicalKey); err != nil {
		return err
	}
	if err := appendJournalTx(ctx, tx, OpGCDelete, d.LogicalObjectID, d.RepresentationID, 0, d.PhysicalKey, `{"source":"gc"}`, time.Now().UTC()); err != nil {
		return err
	}
	return tx.Commit()
}

// RetireSupersededRepresentations moves superseded representations of objectID (older than gracePeriod)
// into 'retired' state and schedules their physical keys for safe GC.
// By default keepIdentity=true preserves the last valid identity representation as a recovery safety net.
func (s *Store) RetireSupersededRepresentations(ctx context.Context, objectID string, keepIdentity bool, gracePeriod time.Duration) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	cutoff := time.Now().UTC().Add(-gracePeriod).Format(time.RFC3339Nano)
	rows, err := tx.QueryContext(ctx, `
		SELECT id, engine, physical_object_key, manifest_key, created_at
		FROM representations
		WHERE logical_object_id = ? AND state = 'superseded'`, objectID)
	if err != nil {
		return nil, err
	}

	type candRow struct {
		id, engine, physKey, manKey, createdAt string
	}
	var toRetire []candRow
	for rows.Next() {
		var r candRow
		if err := rows.Scan(&r.id, &r.engine, &r.physKey, &r.manKey, &r.createdAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if keepIdentity && r.engine == "identity" {
			continue
		}
		if gracePeriod > 0 && r.createdAt > cutoff {
			continue
		}
		toRetire = append(toRetire, r)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	var retiredKeys []string
	for _, r := range toRetire {
		if _, err := tx.ExecContext(ctx, "UPDATE representations SET state = ? WHERE id = ?", string(manifest.StateRetired), r.id); err != nil {
			return nil, err
		}
		if err := appendJournalTx(ctx, tx, OpRepRetire, objectID, r.id, 0, r.physKey, "", now); err != nil {
			return nil, err
		}
		if r.physKey != "" {
			retiredKeys = append(retiredKeys, r.physKey)
			if _, err := tx.ExecContext(ctx, `
				INSERT OR IGNORE INTO pending_deletions (physical_key, representation_id, logical_object_id, eligible_after, created_at)
				VALUES (?, ?, ?, ?, ?)`,
				r.physKey, r.id, objectID, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
			); err != nil {
				return nil, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return retiredKeys, nil
}

// ReclaimExpiredJobLeases sweeps expired 'running' optimization jobs back to 'pending' or 'failed'.
func (s *Store) ReclaimExpiredJobLeases(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := reclaimExpiredLeasesTx(ctx, tx, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	return tx.Commit()
}

// HasRepresentationForPhysicalKey returns true if any catalog representation references physicalKey.
func (s *Store) HasRepresentationForPhysicalKey(ctx context.Context, physicalKey string) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM representations WHERE physical_object_key = ? OR manifest_key = ?", physicalKey, physicalKey).Scan(&count)
	return count > 0, err
}

// HasLiveRepresentationForPhysicalKey returns true if any non-retired representation still needs physicalKey.
func (s *Store) HasLiveRepresentationForPhysicalKey(ctx context.Context, physicalKey string) (bool, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM representations
		WHERE (physical_object_key = ? OR manifest_key = ?)
		  AND state IN ('pending', 'verifying', 'active', 'superseded')`,
		physicalKey, physicalKey,
	).Scan(&count)
	return count > 0, err
}

// SystemGCStats summarizes pending physical deletions and live read leases.
type SystemGCStats struct {
	PendingDeletions int64 `json:"pending_deletions"`
	ActiveReadLeases int64 `json:"active_read_leases"`
}

// GCStats returns current counts of queued physical deletions and unexpired read leases.
func (s *Store) GCStats(ctx context.Context) (SystemGCStats, error) {
	var st SystemGCStats
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pending_deletions").Scan(&st.PendingDeletions); err != nil {
		return st, err
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM read_leases WHERE expires_at > ?", nowStr).Scan(&st.ActiveReadLeases); err != nil {
		return st, err
	}
	return st, nil
}

