package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"iris/internal/manifest"
	"time"
)

var (
	ErrStaleFence = errors.New("stale fencing token or expired lease")
	ErrJobNotFound = errors.New("optimization job not found")
)

// FormatHistory summarizes past compression outcomes for a detected format.
type FormatHistory struct {
	Format          string
	SampleCount     int
	AvgSavingsRatio float64
}

// EnqueueJob inserts a new pending optimization job into SQLite.
func (s *Store) EnqueueJob(ctx context.Context, job manifest.OptimizationJob) error {
	if job.ID == "" || job.LogicalObjectID == "" {
		return fmt.Errorf("job ID and logical_object_id are required")
	}
	if job.MaxAttempts <= 0 {
		job.MaxAttempts = 3
	}
	now := time.Now().UTC()
	if job.CreatedAt.IsZero() {
		job.CreatedAt = now
	}
	if job.UpdatedAt.IsZero() {
		job.UpdatedAt = now
	}
	if job.NextRunAt.IsZero() {
		job.NextRunAt = now
	}

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO optimization_jobs (
			id, logical_object_id, state, priority, requested_level,
			attempt_count, max_attempts, lease_owner, lease_expiry,
			expected_object_generation, expected_generation, fencing_token, decision_json,
			error_details, next_run_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, '', '', ?, ?, 0, ?, '', ?, ?, ?)`,
		job.ID, job.LogicalObjectID, string(manifest.JobPending), job.Priority, job.RequestedLevel,
		job.AttemptCount, job.MaxAttempts, job.ExpectedObjectGeneration, job.ExpectedGeneration, job.DecisionJSON,
		job.NextRunAt.UTC().Format(time.RFC3339Nano),
		job.CreatedAt.UTC().Format(time.RFC3339Nano),
		job.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("enqueue optimization job: %w", err)
	}
	return nil
}

// ClaimNextJob atomically selects the highest-priority pending job due to run,
// increments its fencing token and attempt count, and assigns a lease.
// Returns (nil, nil) if no runnable pending job exists.
func (s *Store) ClaimNextJob(ctx context.Context, workerID string, leaseDuration time.Duration) (*manifest.OptimizationJob, error) {
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)
	expiry := now.Add(leaseDuration)
	expiryStr := expiry.Format(time.RFC3339Nano)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin claim tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Reclaim any expired running leases back to pending/failed before claiming.
	if err := reclaimExpiredLeasesTx(ctx, tx, nowStr); err != nil {
		return nil, err
	}

	var jobID string
	err = tx.QueryRowContext(ctx, `
		SELECT id FROM optimization_jobs
		WHERE state = 'pending' AND next_run_at <= ?
		ORDER BY priority DESC, created_at ASC
		LIMIT 1`, nowStr).Scan(&jobID)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Commit()
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("select next pending job: %w", err)
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE optimization_jobs
		SET state = 'running',
			attempt_count = attempt_count + 1,
			lease_owner = ?,
			lease_expiry = ?,
			fencing_token = fencing_token + 1,
			updated_at = ?
		WHERE id = ? AND state = 'pending'`,
		workerID, expiryStr, nowStr, jobID,
	)
	if err != nil {
		return nil, fmt.Errorf("claim job %s: %w", jobID, err)
	}
	if rows, _ := res.RowsAffected(); rows != 1 {
		return nil, nil
	}

	job, err := scanJobRow(tx.QueryRowContext(ctx, `
		SELECT id, logical_object_id, state, priority, requested_level,
			attempt_count, max_attempts, lease_owner, lease_expiry,
			expected_object_generation, expected_generation, fencing_token, decision_json,
			error_details, next_run_at, created_at, updated_at
		FROM optimization_jobs WHERE id = ?`, jobID))
	if err != nil {
		return nil, fmt.Errorf("reload claimed job %s: %w", jobID, err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit claim tx: %w", err)
	}
	return &job, nil
}

func reclaimExpiredLeasesTx(ctx context.Context, tx *sql.Tx, nowStr string) error {
	if _, err := tx.ExecContext(ctx, `
		UPDATE optimization_jobs
		SET state = CASE WHEN attempt_count >= max_attempts THEN 'failed' ELSE 'pending' END,
			lease_owner = '',
			lease_expiry = '',
			error_details = CASE WHEN error_details = '' THEN 'worker lease expired' ELSE error_details END,
			updated_at = ?
		WHERE state = 'running' AND lease_expiry != '' AND lease_expiry < ?`,
		nowStr, nowStr,
	); err != nil {
		return fmt.Errorf("reclaim expired leases: %w", err)
	}
	return nil
}

// ActivateCandidateWithFence atomically promotes a verified candidate representation
// ONLY if the job still holds the matching fencing_token and is in 'running' state.
func (s *Store) ActivateCandidateWithFence(ctx context.Context, jobID string, fencingToken int64, decisionJSON string, candidate manifest.Representation) error {
	if candidate.State != manifest.StateActive {
		return fmt.Errorf("%w: candidate must be active", ErrInvalidState)
	}
	paramsJSON, err := json.Marshal(candidate.EncoderParameters)
	if err != nil {
		return fmt.Errorf("marshal candidate parameters: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin fenced activation tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var currentToken, expectedNumGen int64
	var currentState, expectedGen string
	err = tx.QueryRowContext(ctx, `
		SELECT fencing_token, state, expected_object_generation, expected_generation
		FROM optimization_jobs WHERE id = ?`, jobID).Scan(&currentToken, &currentState, &expectedGen, &expectedNumGen)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s", ErrJobNotFound, jobID)
	}
	if err != nil {
		return fmt.Errorf("check job fence: %w", err)
	}
	if currentState != string(manifest.JobRunning) || tokenMismatch(currentToken, fencingToken) {
		return fmt.Errorf("%w: job=%s state=%s token=%d want=%d", ErrStaleFence, jobID, currentState, currentToken, fencingToken)
	}

	var actualActive string
	var actualNumGen int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(active_representation_id, ''), generation FROM logical_objects WHERE id = ?", candidate.LogicalObjectID).Scan(&actualActive, &actualNumGen); err != nil {
		return fmt.Errorf("verify expected generation: %w", err)
	}
	if expectedGen != "" && actualActive != expectedGen {
		return fmt.Errorf("%w: object active representation changed from %s to %s", ErrStaleFence, expectedGen, actualActive)
	}
	if expectedNumGen > 0 && actualNumGen != expectedNumGen {
		return fmt.Errorf("%w: object generation changed from %d to %d", ErrGenerationMismatch, expectedNumGen, actualNumGen)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE representations SET state = 'superseded'
		WHERE logical_object_id = ? AND state = 'active'`,
		candidate.LogicalObjectID,
	); err != nil {
		return fmt.Errorf("supersede active representation: %w", err)
	}

	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO representations (
			id, logical_object_id, engine, codec, codec_version, encoder_params_json,
			original_size, stored_size, original_sha256, stored_sha256, reconstructed_sha256,
			state, physical_object_key, manifest_key, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?)`,
		candidate.ID, candidate.LogicalObjectID, candidate.Engine, candidate.Codec, candidate.CodecVersion, string(paramsJSON),
		candidate.OriginalSize, candidate.StoredSize, candidate.OriginalSHA256, candidate.StoredSHA256, candidate.ReconstructedSHA256,
		candidate.PhysicalObjectKey, candidate.ManifestKey, candidate.CreatedAt.UTC().Format(time.RFC3339Nano),
	); err != nil {
		return fmt.Errorf("insert active candidate: %w", err)
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE logical_objects
		SET active_representation_id = ?, generation = generation + 1, updated_at = ?
		WHERE id = ? AND generation = ?`,
		candidate.ID, nowStr, candidate.LogicalObjectID, actualNumGen,
	)
	if err != nil {
		return fmt.Errorf("update active pointer: %w", err)
	}
	if rows, _ := res.RowsAffected(); rows != 1 {
		return fmt.Errorf("%w: concurrent generation change on %s", ErrGenerationMismatch, candidate.LogicalObjectID)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE optimization_jobs
		SET state = 'completed',
			lease_owner = '',
			lease_expiry = '',
			decision_json = ?,
			error_details = '',
			updated_at = ?
		WHERE id = ? AND fencing_token = ?`,
		decisionJSON, nowStr, jobID, fencingToken,
	); err != nil {
		return fmt.Errorf("mark job completed: %w", err)
	}

	if err := appendJournalTx(ctx, tx, OpCandidateActivate, candidate.LogicalObjectID, candidate.ID, actualNumGen+1, candidate.PhysicalObjectKey, decisionJSON, time.Now().UTC()); err != nil {
		return err
	}

	return tx.Commit()
}

// CompleteJobSkipped marks a running job as skipped (identity retained) while checking its fencing token.
func (s *Store) CompleteJobSkipped(ctx context.Context, jobID string, fencingToken int64, decisionJSON, reason string) error {
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
		UPDATE optimization_jobs
		SET state = 'skipped',
			lease_owner = '',
			lease_expiry = '',
			decision_json = ?,
			error_details = ?,
			updated_at = ?
		WHERE id = ? AND state = 'running' AND fencing_token = ?`,
		decisionJSON, reason, nowStr, jobID, fencingToken,
	)
	if err != nil {
		return fmt.Errorf("mark job skipped: %w", err)
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return ErrStaleFence
	}
	return nil
}

// FailOrRetryJob either schedules a retry with backoff or transitions the job to 'failed'.
func (s *Store) FailOrRetryJob(ctx context.Context, jobID string, fencingToken int64, decisionJSON, errMsg string, retryDelay time.Duration) (manifest.JobState, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	var attempts, maxAttempts int
	var token int64
	var state string
	err = tx.QueryRowContext(ctx, `
		SELECT attempt_count, max_attempts, fencing_token, state
		FROM optimization_jobs WHERE id = ?`, jobID).Scan(&attempts, &maxAttempts, &token, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrJobNotFound
	}
	if err != nil {
		return "", err
	}
	if state != string(manifest.JobRunning) || token != fencingToken {
		return "", ErrStaleFence
	}

	now := time.Now().UTC()
	nextState := manifest.JobFailed
	nextRun := now
	if attempts < maxAttempts && retryDelay > 0 {
		nextState = manifest.JobPending
		nextRun = now.Add(retryDelay)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE optimization_jobs
		SET state = ?,
			lease_owner = '',
			lease_expiry = '',
			decision_json = CASE WHEN ? != '' THEN ? ELSE decision_json END,
			error_details = ?,
			next_run_at = ?,
			updated_at = ?
		WHERE id = ?`,
		string(nextState), decisionJSON, decisionJSON, errMsg,
		nextRun.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), jobID,
	); err != nil {
		return "", fmt.Errorf("update job retry/fail: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}
	return nextState, nil
}

// CancelJob marks a pending or running job as cancelled.
func (s *Store) CancelJob(ctx context.Context, jobID string) error {
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
		UPDATE optimization_jobs
		SET state = 'cancelled',
			lease_owner = '',
			lease_expiry = '',
			error_details = 'cancelled by user/request',
			updated_at = ?
		WHERE id = ? AND state IN ('pending', 'running')`,
		nowStr, jobID,
	)
	if err != nil {
		return fmt.Errorf("cancel job %s: %w", jobID, err)
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		// Check if job exists at all
		var state string
		err := s.db.QueryRowContext(ctx, "SELECT state FROM optimization_jobs WHERE id = ?", jobID).Scan(&state)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrJobNotFound, jobID)
		}
		if err != nil {
			return err
		}
		return fmt.Errorf("job %s is already in terminal state %q", jobID, state)
	}
	return nil
}

// GetJob retrieves a single optimization job by ID.
func (s *Store) GetJob(ctx context.Context, jobID string) (manifest.OptimizationJob, error) {
	job, err := scanJobRow(s.db.QueryRowContext(ctx, `
		SELECT id, logical_object_id, state, priority, requested_level,
			attempt_count, max_attempts, lease_owner, lease_expiry,
			expected_object_generation, expected_generation, fencing_token, decision_json,
			error_details, next_run_at, created_at, updated_at
		FROM optimization_jobs WHERE id = ?`, jobID))
	if errors.Is(err, sql.ErrNoRows) {
		return manifest.OptimizationJob{}, fmt.Errorf("%w: %s", ErrJobNotFound, jobID)
	}
	return job, err
}

// ListJobs returns recent optimization jobs ordered newest first.
func (s *Store) ListJobs(ctx context.Context, limit int) ([]manifest.OptimizationJob, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, logical_object_id, state, priority, requested_level,
			attempt_count, max_attempts, lease_owner, lease_expiry,
			expected_object_generation, expected_generation, fencing_token, decision_json,
			error_details, next_run_at, created_at, updated_at
		FROM optimization_jobs
		ORDER BY created_at DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()

	var out []manifest.OptimizationJob
	for rows.Next() {
		job, err := scanJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

// ListJobsByObject returns job IDs belonging to a logical object.
func (s *Store) ListJobsByObject(ctx context.Context, objectID string) ([]manifest.OptimizationJob, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, logical_object_id, state, priority, requested_level,
			attempt_count, max_attempts, lease_owner, lease_expiry,
			expected_object_generation, expected_generation, fencing_token, decision_json,
			error_details, next_run_at, created_at, updated_at
		FROM optimization_jobs
		WHERE logical_object_id = ?
		ORDER BY created_at DESC`, objectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []manifest.OptimizationJob
	for rows.Next() {
		job, err := scanJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

// CountPendingJobs returns the number of jobs currently in 'pending' state.
func (s *Store) CountPendingJobs(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM optimization_jobs WHERE state = 'pending'").Scan(&count)
	return count, err
}

// GetFormatHistory computes historical savings ratios from active optimized representations of the same format.
func (s *Store) GetFormatHistory(ctx context.Context, format string) (FormatHistory, error) {
	hist := FormatHistory{Format: format}
	if format == "" {
		return hist, nil
	}
	var avg sql.NullFloat64
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*), AVG(CASE WHEN r.original_size > 0 THEN (1.0 - (CAST(r.stored_size AS REAL) / CAST(r.original_size AS REAL))) ELSE 0 END)
		FROM representations r
		JOIN logical_objects o ON o.id = r.logical_object_id
		WHERE o.detected_format = ? AND r.state = 'active' AND r.engine != 'identity'`,
		format,
	).Scan(&hist.SampleCount, &avg)
	if err != nil {
		return hist, err
	}
	if avg.Valid {
		hist.AvgSavingsRatio = avg.Float64
	}
	return hist, nil
}

func scanJobRow(rs rowScanner) (manifest.OptimizationJob, error) {
	var job manifest.OptimizationJob
	var stateStr, leaseExpStr, nextRunStr, createdStr, updatedStr string
	err := rs.Scan(
		&job.ID, &job.LogicalObjectID, &stateStr, &job.Priority, &job.RequestedLevel,
		&job.AttemptCount, &job.MaxAttempts, &job.LeaseOwner, &leaseExpStr,
		&job.ExpectedObjectGeneration, &job.ExpectedGeneration, &job.FencingToken, &job.DecisionJSON,
		&job.ErrorDetails, &nextRunStr, &createdStr, &updatedStr,
	)
	if err != nil {
		return manifest.OptimizationJob{}, err
	}
	job.State = manifest.JobState(stateStr)
	if leaseExpStr != "" {
		if t, err := time.Parse(time.RFC3339Nano, leaseExpStr); err == nil {
			job.LeaseExpiry = &t
		}
	}
	job.NextRunAt, _ = time.Parse(time.RFC3339Nano, nextRunStr)
	job.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	job.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
	return job, nil
}

func tokenMismatch(a, b int64) bool {
	return a != b
}

