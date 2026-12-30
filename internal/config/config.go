package config

import (
	"os"
	"strconv"
)

// Config holds runtime configuration for the IRIS server and storage adapters.
type Config struct {
	ListenAddr     string
	StorageBackend string // "minio" or "local"
	LocalStoreDir  string
	SQLitePath     string
	WebDistDir      string
	ManifestHMACKey string
	MaxUploadBytes  int64
	MultipartPart  int64

	// Phase 3 Resource & Scheduler Limits
	MaxConcurrentJobs       int
	GlobalMemoryBudgetBytes int64
	PerJobMemoryLimitBytes  int64
	PerJobTimeoutSeconds    int
	JobMaxAttempts          int
	JobLeaseSeconds         int

	MinIO MinIOConfig
}

// MinIOConfig holds S3-compatible MinIO connection settings.
// Credentials are isolated inside the storage adapter and never passed to codecs.
type MinIOConfig struct {
	Endpoint  string
	AccessKey string
	SecretKey string
	Bucket    string
	UseSSL    bool
	Region    string
}

// LoadFromEnv returns a Config populated from environment variables with safe defaults.
func LoadFromEnv() Config {
	return Config{
		ListenAddr:     envOrDefault("IRIS_LISTEN_ADDR", ":8080"),
		StorageBackend: envOrDefault("IRIS_STORAGE_BACKEND", "local"),
		LocalStoreDir:           envOrDefault("IRIS_LOCAL_STORE_DIR", "./data/objects"),
		SQLitePath:              envOrDefault("IRIS_SQLITE_PATH", "./data/iris.db"),
		WebDistDir:              envOrDefault("IRIS_WEB_DIST_DIR", "./web/dist"),
		ManifestHMACKey:         envOrDefault("IRIS_MANIFEST_HMAC_KEY", ""),
		MaxUploadBytes:          envInt64OrDefault("IRIS_MAX_UPLOAD_BYTES", 2<<30), // 2 GiB default
		MultipartPart:           envInt64OrDefault("IRIS_MULTIPART_PART_BYTES", 16<<20),
		MaxConcurrentJobs:       int(envInt64OrDefault("IRIS_MAX_CONCURRENT_JOBS", 2)),
		GlobalMemoryBudgetBytes: envInt64OrDefault("IRIS_GLOBAL_MEMORY_BUDGET_BYTES", 256<<20), // 256 MiB
		PerJobMemoryLimitBytes:  envInt64OrDefault("IRIS_PER_JOB_MEMORY_LIMIT_BYTES", 64<<20),   // 64 MiB
		PerJobTimeoutSeconds:    int(envInt64OrDefault("IRIS_PER_JOB_TIMEOUT_SECONDS", 120)),
		JobMaxAttempts:          int(envInt64OrDefault("IRIS_JOB_MAX_ATTEMPTS", 3)),
		JobLeaseSeconds:         int(envInt64OrDefault("IRIS_JOB_LEASE_SECONDS", 60)),
		MinIO: MinIOConfig{
			Endpoint:  envOrDefault("IRIS_MINIO_ENDPOINT", "localhost:9000"),
			AccessKey: envOrDefault("IRIS_MINIO_ACCESS_KEY", "minioadmin"),
			SecretKey: envOrDefault("IRIS_MINIO_SECRET_KEY", "minioadmin"),
			Bucket:    envOrDefault("IRIS_MINIO_BUCKET", "iris-objects"),
			UseSSL:    envBoolOrDefault("IRIS_MINIO_USE_SSL", false),
			Region:    envOrDefault("IRIS_MINIO_REGION", "us-east-1"),
		},
	}
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt64OrDefault(key string, fallback int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func envBoolOrDefault(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

