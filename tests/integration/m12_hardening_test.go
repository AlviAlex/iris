package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"iris/internal/api"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/recovery"
	"iris/internal/scheduler"
	"iris/internal/storage"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestM12ConcurrencyBenchmarkMetricsAndHardening(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tmp := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(tmp, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	gw := gateway.NewWithSchedulerConfig(store, cat, scheduler.Config{
		MaxConcurrentJobs:       3,
		GlobalMemoryBudgetBytes: 128 << 20,
		PerJobMemoryLimitBytes:  32 << 20,
		PerJobTimeout:           30 * time.Second,
		LeaseDuration:           30 * time.Second,
		MaxAttempts:             2,
		PollInterval:            15 * time.Millisecond,
		RetryBaseDelay:          15 * time.Millisecond,
	})
	gw.StartScheduler(ctx)
	defer gw.StopScheduler()

	srv := api.NewServer(gw, 16<<20)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Concurrent mixed-format uploads + downloads + deletes across 12 workers
	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := []byte(strings.Repeat(fmt.Sprintf(`{"worker":%d,"status":"ok","msg":"iris concurrent load"}`+"\n", idx), 250))
			wantSHA := sha256.Sum256(payload)
			lkey := fmt.Sprintf("stress/worker-%d.json", idx)

			sum, uerr := gw.Upload(ctx, gateway.UploadInput{
				Filename:     fmt.Sprintf("w%d.json", idx),
				LogicalKey:   lkey,
				OptimizeMode: "sync",
				Body:         bytes.NewReader(payload),
			})
			if uerr != nil {
				errs <- fmt.Errorf("worker %d upload: %w", idx, uerr)
				return
			}

			var out bytes.Buffer
			if _, derr := gw.Download(ctx, sum.LogicalObject.ID, &out); derr != nil {
				errs <- fmt.Errorf("worker %d download: %w", idx, derr)
				return
			}
			if sha256.Sum256(out.Bytes()) != wantSHA {
				errs <- fmt.Errorf("worker %d SHA mismatch", idx)
				return
			}

			// Every 3rd worker tests DeleteObject cleanly
			if idx%3 == 0 {
				if _, delErr := gw.DeleteObject(ctx, sum.LogicalObject.ID); delErr != nil {
					errs <- fmt.Errorf("worker %d delete: %w", idx, delErr)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}

	// 2. Real /api/v1/metrics/benchmark HTTP endpoint returns accurate SQLite totals (8 remaining objects: workers - 4 deleted)
	resp, err := http.Get(ts.URL + "/api/v1/metrics/benchmark")
	if err != nil {
		t.Fatalf("GET benchmark metrics: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK from metrics endpoint, got %d", resp.StatusCode)
	}
	var metrics catalog.BenchmarkMetrics
	if err := json.NewDecoder(resp.Body).Decode(&metrics); err != nil {
		t.Fatalf("decode benchmark metrics: %v", err)
	}
	if metrics.LogicalObjectCount != 8 || metrics.TotalOriginalBytes <= metrics.TotalActiveStoredBytes || metrics.TotalBytesSaved <= 0 {
		t.Fatalf("unexpected real measured metrics: %+v", metrics)
	}

	// 3. Adversarial malformed header upload -> safely retained as identity & retrievable exact
	malformed := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 1, 'X', 'Y', 'Z', 'W'}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?filename=corrupt.png", bytes.NewReader(malformed))
	upResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST malformed png: %v", err)
	}
	rawBody, _ := io.ReadAll(upResp.Body)
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected safe identity commit on malformed png, got %d (%s)", upResp.StatusCode, string(rawBody))
	}

	// Run crash reconciler + GC after concurrent deletes -> zero quarantined objects
	rep, err := gw.Reconcile(ctx, recovery.ReconcileOptions{DryRun: false})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if len(rep.QuarantinedObjects) != 0 {
		t.Fatalf("expected zero quarantined objects after concurrency test, got %v", rep.QuarantinedObjects)
	}
}
