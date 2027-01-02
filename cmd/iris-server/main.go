package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"iris/internal/api"
	"iris/internal/catalog"
	"iris/internal/config"
	"iris/internal/gateway"
	"iris/internal/recovery"
	"iris/internal/scheduler"
	"iris/internal/storage"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	cfg := config.LoadFromEnv()

	flag.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "HTTP listen address")
	flag.StringVar(&cfg.StorageBackend, "storage", cfg.StorageBackend, "Object storage backend: local or minio")
	flag.StringVar(&cfg.LocalStoreDir, "local-dir", cfg.LocalStoreDir, "Local object storage directory")
	flag.StringVar(&cfg.SQLitePath, "sqlite", cfg.SQLitePath, "SQLite catalog database path")
	flag.StringVar(&cfg.WebDistDir, "web-dir", cfg.WebDistDir, "Static React frontend dist directory")
	flag.IntVar(&cfg.MaxConcurrentJobs, "max-jobs", cfg.MaxConcurrentJobs, "Max concurrent optimization jobs")
	flag.Int64Var(&cfg.GlobalMemoryBudgetBytes, "mem-budget", cfg.GlobalMemoryBudgetBytes, "Global optimization memory budget in bytes")
	flag.StringVar(&cfg.MinIO.Endpoint, "minio-endpoint", cfg.MinIO.Endpoint, "MinIO S3 endpoint")
	flag.StringVar(&cfg.MinIO.Bucket, "minio-bucket", cfg.MinIO.Bucket, "MinIO bucket name")
	backupCatalogPath := flag.String("backup-catalog", "", "Write a verified SQLite catalog backup to path and exit")
	runReconcile := flag.Bool("reconcile", false, "Run crash reconciliation + safe read-lease GC and exit")
	exportDir := flag.String("export-dir", "", "Export all active objects as raw verified original bytes to dir and exit")
	verifyExportDir := flag.String("verify-export", "", "Verify an existing lossless export bundle on disk and exit")
	flag.Parse()

	if *verifyExportDir != "" {
		m, verr := recovery.VerifyExportBundle(*verifyExportDir)
		if verr != nil {
			log.Fatalf("export bundle verification failed: %v", verr)
		}
		out, _ := json.MarshalIndent(m, "", "  ")
		fmt.Println(string(out))
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cat, err := catalog.Open(cfg.SQLitePath)
	if err != nil {
		log.Fatalf("failed opening SQLite catalog (%s): %v", cfg.SQLitePath, err)
	}
	defer func() {
		if err := cat.Close(); err != nil {
			log.Printf("catalog close error: %v", err)
		}
	}()

	store, err := buildObjectStore(ctx, cfg)
	if err != nil {
		log.Fatalf("failed initializing object store (%s): %v", cfg.StorageBackend, err)
	}

	gw := gateway.NewWithSchedulerConfig(store, cat, scheduler.Config{
		MaxConcurrentJobs:       cfg.MaxConcurrentJobs,
		GlobalMemoryBudgetBytes: cfg.GlobalMemoryBudgetBytes,
		PerJobMemoryLimitBytes:  cfg.PerJobMemoryLimitBytes,
		PerJobTimeout:           time.Duration(cfg.PerJobTimeoutSeconds) * time.Second,
		LeaseDuration:           time.Duration(cfg.JobLeaseSeconds) * time.Second,
		MaxAttempts:             cfg.JobMaxAttempts,
	})
	if cfg.ManifestHMACKey != "" {
		gw.SetManifestHMACKey([]byte(cfg.ManifestHMACKey))
	} else if key, ksrc, kerr := loadOrInitLocalHMACKey(cfg.SQLitePath); kerr == nil && len(key) > 0 {
		gw.SetManifestHMACKey(key)
		log.Printf("[IRIS] manifest HMAC key loaded from %s", ksrc)
	} else if kerr != nil {
		log.Printf("[IRIS WARN] using ephemeral manifest HMAC key (%v); manifests signed in this session cannot verify across restarts", kerr)
	}

	if *backupCatalogPath != "" {
		if err := gw.BackupCatalog(ctx, *backupCatalogPath); err != nil {
			log.Fatalf("catalog backup failed: %v", err)
		}
		log.Printf("[IRIS] catalog backup written cleanly to %s", *backupCatalogPath)
		return
	}
	if *runReconcile {
		rep, err := gw.Reconcile(ctx, recovery.ReconcileOptions{DryRun: false})
		if err != nil {
			log.Fatalf("reconcile failed: %v", err)
		}
		gcKeys, gcErr := gw.CollectGarbage(ctx)
		if gcErr != nil {
			log.Fatalf("collect garbage failed: %v", gcErr)
		}
		rep.GarbageCollectedKeys = append(rep.GarbageCollectedKeys, gcKeys...)
		out, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(out))
		return
	}
	if *exportDir != "" {
		rep, err := gw.ExportOriginalBundle(ctx, *exportDir)
		if err != nil {
			log.Fatalf("export failed: %v", err)
		}
		if _, err := recovery.VerifyExportBundle(*exportDir); err != nil {
			log.Fatalf("post-export verification failed: %v", err)
		}
		out, _ := json.MarshalIndent(rep, "", "  ")
		fmt.Println(string(out))
		return
	}

	gw.StartScheduler(ctx)
	defer gw.StopScheduler()

	go runBackgroundMaintenance(ctx, gw, 60*time.Second)

	srv := api.NewServer(gw, cfg.MaxUploadBytes, cfg.WebDistDir)

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	go func() {
		log.Printf("[IRIS M13] listening on %s (backend=%s sqlite=%s max_jobs=%d mem_budget=%dMB)",
			cfg.ListenAddr, cfg.StorageBackend, cfg.SQLitePath, cfg.MaxConcurrentJobs, cfg.GlobalMemoryBudgetBytes>>20)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server failed: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("[IRIS] shutting down gracefully...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown error: %v", err)
	}
}

func buildObjectStore(ctx context.Context, cfg config.Config) (storage.ObjectStore, error) {
	switch cfg.StorageBackend {
	case "minio":
		return storage.NewMinIOStore(ctx, cfg.MinIO, cfg.MultipartPart)
	case "local":
		return storage.NewLocalStore(cfg.LocalStoreDir)
	default:
		return nil, fmt.Errorf("unsupported storage backend %q (expected 'minio' or 'local')", cfg.StorageBackend)
	}
}

func loadOrInitLocalHMACKey(sqlitePath string) ([]byte, string, error) {
	if sqlitePath == "" || sqlitePath == ":memory:" {
		return nil, "", fmt.Errorf("in-memory catalog has no persistent directory")
	}
	keyPath := filepath.Join(filepath.Dir(sqlitePath), "manifest.key")
	if b, err := os.ReadFile(keyPath); err == nil {
		trimmed := strings.TrimSpace(string(b))
		if trimmed != "" {
			return []byte(trimmed), keyPath, nil
		}
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, "", err
	}
	hexKey := hex.EncodeToString(raw)
	if err := os.WriteFile(keyPath, []byte(hexKey+"\n"), 0o600); err != nil {
		return nil, "", err
	}
	return []byte(hexKey), keyPath, nil
}

func runBackgroundMaintenance(ctx context.Context, gw *gateway.Gateway, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			if retired, deleted, err := gw.RunMaintenanceSweep(sweepCtx, 24*time.Hour, true); err == nil && (retired > 0 || len(deleted) > 0) {
				log.Printf("[IRIS GC] maintenance sweep: retired=%d deleted_keys=%d", retired, len(deleted))
			}
			cancel()
		}
	}
}
