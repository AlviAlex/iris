package storage

import (
	"context"
	"errors"
	"io"
)

// ErrObjectNotFound is returned when a physical key does not exist in the backing store.
var ErrObjectNotFound = errors.New("physical object not found")

// ObjectInfo holds basic metadata returned by the object store after PutStream or Stat.
type ObjectInfo struct {
	Key  string
	Size int64
	ETag string
}

// ObjectStore defines the credential-isolated interface to the physical object store (MinIO / S3 or local FS).
// Codecs and workers must never hold S3 credentials directly; all physical I/O goes through this adapter.
type ObjectStore interface {
	// PutStream streams bytes from r to key. If size < 0, the adapter streams using unknown-size multipart upload.
	PutStream(ctx context.Context, key string, r io.Reader, size int64, contentType string) (ObjectInfo, error)

	// GetStream opens a streaming reader for key. Callers must close the returned ReadCloser.
	GetStream(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error)

	// GetRange reads up to length bytes starting at offset for bounded sample inspection.
	GetRange(ctx context.Context, key string, offset int64, length int64) ([]byte, error)

	// Stat retrieves size and ETag metadata for key without reading its body.
	Stat(ctx context.Context, key string) (ObjectInfo, error)

	// Delete removes a physical object key (used for rollback or post-retention GC).
	Delete(ctx context.Context, key string) error

	// HealthCheck verifies connectivity/access to the backing store.
	HealthCheck(ctx context.Context) error
}

