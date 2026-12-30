package catalog

import (
	"context"
	"database/sql"
	"fmt"
)

// FormatMetric aggregates real measured byte statistics per detected format.
type FormatMetric struct {
	Format        string  `json:"format"`
	ObjectCount   int64   `json:"object_count"`
	OriginalBytes int64   `json:"original_bytes"`
	StoredBytes   int64   `json:"stored_bytes"`
	SavedBytes    int64   `json:"saved_bytes"`
	Ratio         float64 `json:"ratio"`
}

// BenchmarkMetrics holds real SQLite-measured storage and job counters (never fabricated).
type BenchmarkMetrics struct {
	LogicalObjectCount     int64          `json:"logical_object_count"`
	TotalOriginalBytes     int64          `json:"total_original_bytes"`
	TotalActiveStoredBytes int64          `json:"total_active_stored_bytes"`
	TotalBytesSaved        int64          `json:"total_bytes_saved"`
	CompressionRatio       float64        `json:"compression_ratio"`
	SpaceSavingsPct        float64        `json:"space_savings_pct"`
	CompletedJobs          int64          `json:"completed_jobs"`
	SkippedJobs            int64          `json:"skipped_jobs"`
	FailedJobs             int64          `json:"failed_jobs"`
	CancelledJobs          int64          `json:"cancelled_jobs"`
	ActiveRepresentations  int64          `json:"active_representations"`
	RetiredRepresentations int64          `json:"retired_representations"`
	FormatBreakdown        []FormatMetric `json:"format_breakdown"`
}

// BenchmarkMetrics computes exact storage and job metrics directly from committed SQLite tables.
func (s *Store) BenchmarkMetrics(ctx context.Context) (BenchmarkMetrics, error) {
	var m BenchmarkMetrics
	row := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(lo.id),
			COALESCE(SUM(r.original_size), 0),
			COALESCE(SUM(r.stored_size), 0)
		FROM logical_objects lo
		LEFT JOIN representations r ON r.id = lo.active_representation_id
	`)
	if err := row.Scan(&m.LogicalObjectCount, &m.TotalOriginalBytes, &m.TotalActiveStoredBytes); err != nil {
		return m, fmt.Errorf("aggregate active object metrics: %w", err)
	}
	m.TotalBytesSaved = m.TotalOriginalBytes - m.TotalActiveStoredBytes
	if m.TotalOriginalBytes > 0 {
		m.CompressionRatio = float64(m.TotalActiveStoredBytes) / float64(m.TotalOriginalBytes)
		m.SpaceSavingsPct = (float64(m.TotalBytesSaved) / float64(m.TotalOriginalBytes)) * 100.0
	} else {
		m.CompressionRatio = 1.0
	}

	jobRows, err := s.db.QueryContext(ctx, `SELECT state, COUNT(*) FROM optimization_jobs GROUP BY state`)
	if err != nil {
		return m, fmt.Errorf("aggregate job states: %w", err)
	}
	defer jobRows.Close()
	for jobRows.Next() {
		var st string
		var cnt int64
		if err := jobRows.Scan(&st, &cnt); err != nil {
			return m, err
		}
		switch st {
		case "completed":
			m.CompletedJobs = cnt
		case "skipped":
			m.SkippedJobs = cnt
		case "failed":
			m.FailedJobs = cnt
		case "cancelled":
			m.CancelledJobs = cnt
		}
	}

	repRows, err := s.db.QueryContext(ctx, `SELECT state, COUNT(*) FROM representations GROUP BY state`)
	if err != nil {
		return m, fmt.Errorf("aggregate representation states: %w", err)
	}
	defer repRows.Close()
	for repRows.Next() {
		var st string
		var cnt int64
		if err := repRows.Scan(&st, &cnt); err != nil {
			return m, err
		}
		switch st {
		case "active":
			m.ActiveRepresentations = cnt
		case "retired", "superseded":
			m.RetiredRepresentations += cnt
		}
	}

	fmtRows, err := s.db.QueryContext(ctx, `
		SELECT
			COALESCE(NULLIF(lo.detected_format, ''), 'unknown') AS fmt,
			COUNT(lo.id),
			COALESCE(SUM(r.original_size), 0),
			COALESCE(SUM(r.stored_size), 0)
		FROM logical_objects lo
		LEFT JOIN representations r ON r.id = lo.active_representation_id
		GROUP BY fmt
		ORDER BY COUNT(lo.id) DESC, fmt ASC
	`)
	if err != nil && err != sql.ErrNoRows {
		return m, fmt.Errorf("aggregate format breakdown: %w", err)
	}
	if fmtRows != nil {
		defer fmtRows.Close()
		for fmtRows.Next() {
			var fm FormatMetric
			if err := fmtRows.Scan(&fm.Format, &fm.ObjectCount, &fm.OriginalBytes, &fm.StoredBytes); err != nil {
				return m, err
			}
			fm.SavedBytes = fm.OriginalBytes - fm.StoredBytes
			if fm.OriginalBytes > 0 {
				fm.Ratio = float64(fm.StoredBytes) / float64(fm.OriginalBytes)
			} else {
				fm.Ratio = 1.0
			}
			m.FormatBreakdown = append(m.FormatBreakdown, fm)
		}
	}
	return m, nil
}

