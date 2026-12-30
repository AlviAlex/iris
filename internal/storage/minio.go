package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iris/internal/config"
	"net/http"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// MinIOStore implements ObjectStore using an S3-compatible MinIO server.
// All MinIO credentials and client state remain encapsulated here.
type MinIOStore struct {
	client   *minio.Client
	bucket   string
	partSize uint64
}

// NewMinIOStore initializes a MinIO client and ensures the target bucket exists.
func NewMinIOStore(ctx context.Context, cfg config.MinIOConfig, partSize int64) (*MinIOStore, error) {
	if cfg.Endpoint == "" {
		return nil, fmt.Errorf("MinIO endpoint cannot be empty")
	}
	if cfg.Bucket == "" {
		return nil, fmt.Errorf("MinIO bucket cannot be empty")
	}

	client, err := minio.New(cfg.Endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure: cfg.UseSSL,
		Region: cfg.Region,
	})
	if err != nil {
		return nil, fmt.Errorf("init minio client: %w", err)
	}

	exists, err := client.BucketExists(ctx, cfg.Bucket)
	if err != nil {
		return nil, fmt.Errorf("check minio bucket %q: %w", cfg.Bucket, err)
	}
	if !exists {
		if err := client.MakeBucket(ctx, cfg.Bucket, minio.MakeBucketOptions{Region: cfg.Region}); err != nil {
			// Recheck in case of concurrent creation
			existsAfter, err2 := client.BucketExists(ctx, cfg.Bucket)
			if err2 != nil || !existsAfter {
				return nil, fmt.Errorf("create minio bucket %q: %w", cfg.Bucket, err)
			}
		}
	}

	var ps uint64
	if partSize > 0 {
		ps = uint64(partSize)
	} else {
		ps = 16 << 20 // 16 MiB part size for unknown-length streams
	}

	return &MinIOStore{
		client:   client,
		bucket:   cfg.Bucket,
		partSize: ps,
	}, nil
}

func (m *MinIOStore) PutStream(ctx context.Context, key string, r io.Reader, size int64, contentType string) (ObjectInfo, error) {
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	opts := minio.PutObjectOptions{
		ContentType: contentType,
		PartSize:    m.partSize,
	}

	info, err := m.client.PutObject(ctx, m.bucket, key, r, size, opts)
	if err != nil {
		return ObjectInfo{}, fmt.Errorf("minio put %q: %w", key, err)
	}

	return ObjectInfo{
		Key:  info.Key,
		Size: info.Size,
		ETag: info.ETag,
	}, nil
}

func (m *MinIOStore) GetStream(ctx context.Context, key string) (io.ReadCloser, ObjectInfo, error) {
	obj, err := m.client.GetObject(ctx, m.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, ObjectInfo{}, fmt.Errorf("minio get %q: %w", key, err)
	}

	stat, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		if isMinIONotFound(err) {
			return nil, ObjectInfo{}, fmt.Errorf("%w: %s", ErrObjectNotFound, key)
		}
		return nil, ObjectInfo{}, fmt.Errorf("minio stat on get %q: %w", key, err)
	}

	return obj, ObjectInfo{
		Key:  stat.Key,
		Size: stat.Size,
		ETag: stat.ETag,
	}, nil
}

func (m *MinIOStore) GetRange(ctx context.Context, key string, offset int64, length int64) ([]byte, error) {
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("invalid range offset=%d length=%d", offset, length)
	}
	if length == 0 {
		return []byte{}, nil
	}
	opts := minio.GetObjectOptions{}
	if err := opts.SetRange(offset, offset+length-1); err != nil {
		return nil, fmt.Errorf("set range on %q: %w", key, err)
	}
	obj, err := m.client.GetObject(ctx, m.bucket, key, opts)
	if err != nil {
		return nil, fmt.Errorf("minio range get %q: %w", key, err)
	}
	defer obj.Close()

	data, err := io.ReadAll(io.LimitReader(obj, length))
	if err != nil {
		if isMinIONotFound(err) {
			return nil, fmt.Errorf("%w: %s", ErrObjectNotFound, key)
		}
		return nil, fmt.Errorf("minio read range %q: %w", key, err)
	}
	return data, nil
}

func (m *MinIOStore) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	stat, err := m.client.StatObject(ctx, m.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		if isMinIONotFound(err) {
			return ObjectInfo{}, fmt.Errorf("%w: %s", ErrObjectNotFound, key)
		}
		return ObjectInfo{}, fmt.Errorf("minio stat %q: %w", key, err)
	}
	return ObjectInfo{
		Key:  stat.Key,
		Size: stat.Size,
		ETag: stat.ETag,
	}, nil
}

func (m *MinIOStore) Delete(ctx context.Context, key string) error {
	err := m.client.RemoveObject(ctx, m.bucket, key, minio.RemoveObjectOptions{})
	if err != nil && !isMinIONotFound(err) {
		return fmt.Errorf("minio delete %q: %w", key, err)
	}
	return nil
}

func (m *MinIOStore) HealthCheck(ctx context.Context) error {
	exists, err := m.client.BucketExists(ctx, m.bucket)
	if err != nil {
		return fmt.Errorf("minio health check failed: %w", err)
	}
	if !exists {
		return fmt.Errorf("minio bucket %q does not exist", m.bucket)
	}
	return nil
}

func isMinIONotFound(err error) bool {
	var resp minio.ErrorResponse
	if errors.As(err, &resp) {
		return resp.StatusCode == http.StatusNotFound || resp.Code == "NoSuchKey" || resp.Code == "NoSuchBucket"
	}
	return false
}

