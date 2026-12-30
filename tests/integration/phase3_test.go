package integration_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"iris/internal/api"
	"iris/internal/catalog"
	"iris/internal/controller"
	"iris/internal/gateway"
	"iris/internal/manifest"
	"iris/internal/scheduler"
	"iris/internal/storage"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newPhase3TestServer(t *testing.T) (*httptest.Server, *gateway.Gateway) {
	t.Helper()
	tmp := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(tmp, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cat.Close() })

	gw := gateway.NewWithSchedulerConfig(store, cat, scheduler.Config{
		MaxConcurrentJobs:       2,
		GlobalMemoryBudgetBytes: 128 << 20,
		PerJobMemoryLimitBytes:  32 << 20,
		PerJobTimeout:           30 * time.Second,
		LeaseDuration:           30 * time.Second,
		MaxAttempts:             3,
		PollInterval:            20 * time.Millisecond,
		RetryBaseDelay:          20 * time.Millisecond,
	})
	ctx, cancel := context.WithCancel(context.Background())
	gw.StartScheduler(ctx)
	t.Cleanup(func() {
		cancel()
		gw.StopScheduler()
	})

	srv := api.NewServer(gw, 64<<20)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, gw
}

func waitForJobTerminal(t *testing.T, ts *httptest.Server, jobID string) manifest.OptimizationJob {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(ts.URL + "/api/v1/jobs/" + jobID)
		if err != nil {
			t.Fatalf("GET job: %v", err)
		}
		var job manifest.OptimizationJob
		_ = json.NewDecoder(resp.Body).Decode(&job)
		resp.Body.Close()

		switch job.State {
		case manifest.JobCompleted, manifest.JobSkipped, manifest.JobFailed, manifest.JobCancelled:
			return job
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for job %s", jobID)
	return manifest.OptimizationJob{}
}

func TestPhase3AsyncUploadAdaptiveDecisionsAndVerification(t *testing.T) {
	ts, _ := newPhase3TestServer(t)

	// 1. Compressible log -> non-blocking upload returns identity immediately, background job upgrades to text/zstd
	logPayload := []byte(strings.Repeat("2026-12-14T12:00:00Z INFO [iris] async scheduler heartbeat ok\n", 400))
	logSHA := sha256.Sum256(logPayload)

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?filename=app.log", bytes.NewReader(logPayload))
	req.Header.Set("Content-Type", "text/plain")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload log: %v", err)
	}
	var logSummary manifest.ObjectSummary
	_ = json.NewDecoder(resp.Body).Decode(&logSummary)
	resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}
	if logSummary.ActiveRepresentation.Engine != "identity" {
		t.Fatalf("upload must return immediately with identity active, got %s", logSummary.ActiveRepresentation.Engine)
	}
	if logSummary.OptimizationJob == nil {
		t.Fatal("expected queued optimization job in async upload response")
	}

	// Original file must be immediately downloadable even before/during optimization
	dlImmediate, err := http.Get(ts.URL + "/api/v1/objects/" + logSummary.LogicalObject.ID)
	if err != nil {
		t.Fatalf("immediate download: %v", err)
	}
	immBytes, _ := io.ReadAll(dlImmediate.Body)
	dlImmediate.Body.Close()
	if !bytes.Equal(immBytes, logPayload) {
		t.Fatal("immediate download mismatch")
	}

	// Wait for background job completion
	doneLogJob := waitForJobTerminal(t, ts, logSummary.OptimizationJob.ID)
	if doneLogJob.State != manifest.JobCompleted {
		t.Fatalf("expected completed log job, got %s (err=%s)", doneLogJob.State, doneLogJob.ErrorDetails)
	}

	var dec controller.Decision
	if err := json.Unmarshal([]byte(doneLogJob.DecisionJSON), &dec); err != nil {
		t.Fatalf("unmarshal decision: %v", err)
	}
	if dec.Action != controller.ActionCompress || dec.Level != "best" {
		t.Fatalf("expected adaptive compress level=best for small compressible log, got %+v", dec)
	}

	// Verify active representation was upgraded and still downloads byte-exact
	metaResp, _ := http.Get(ts.URL + "/api/v1/objects/" + logSummary.LogicalObject.ID + "/metadata")
	var detail gateway.ObjectDetail
	_ = json.NewDecoder(metaResp.Body).Decode(&detail)
	metaResp.Body.Close()

	if detail.ActiveRepresentation.Engine != "text" || detail.ActiveRepresentation.Codec != "zstd" {
		t.Fatalf("expected active text/zstd after background job, got %s/%s", detail.ActiveRepresentation.Engine, detail.ActiveRepresentation.Codec)
	}
	if detail.ActiveRepresentation.ReconstructedSHA256 != hex.EncodeToString(logSHA[:]) {
		t.Fatal("reconstructed SHA-256 mismatch")
	}

	dlAfter, _ := http.Get(ts.URL + "/api/v1/objects/" + logSummary.LogicalObject.ID)
	afterBytes, _ := io.ReadAll(dlAfter.Body)
	dlAfter.Body.Close()
	if !bytes.Equal(afterBytes, logPayload) {
		t.Fatal("post-optimization download mismatch")
	}

	// 2. Random incompressible binary -> controller samples & skips -> stays identity
	randPayload := make([]byte, 64*1024)
	_, _ = rand.Read(randPayload)
	reqRand, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?filename=noise.bin", bytes.NewReader(randPayload))
	respRand, err := http.DefaultClient.Do(reqRand)
	if err != nil {
		t.Fatalf("upload random: %v", err)
	}
	var randSummary manifest.ObjectSummary
	_ = json.NewDecoder(respRand.Body).Decode(&randSummary)
	respRand.Body.Close()

	doneRandJob := waitForJobTerminal(t, ts, randSummary.OptimizationJob.ID)
	if doneRandJob.State != manifest.JobSkipped {
		t.Fatalf("expected skipped job for incompressible random data, got %s", doneRandJob.State)
	}

	// 3. Compressible binary (e.g. zero-filled SQLite/binary fixture) -> controller picks generic/zstd
	compBin := bytes.Repeat([]byte("SQLite format 3\x00HEADER-DATA-BLOCK-0000"), 1000)
	reqBin, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?filename=empty.db", bytes.NewReader(compBin))
	respBin, err := http.DefaultClient.Do(reqBin)
	if err != nil {
		t.Fatalf("upload compressible binary: %v", err)
	}
	var binSummary manifest.ObjectSummary
	_ = json.NewDecoder(respBin.Body).Decode(&binSummary)
	respBin.Body.Close()

	doneBinJob := waitForJobTerminal(t, ts, binSummary.OptimizationJob.ID)
	if doneBinJob.State != manifest.JobCompleted {
		t.Fatalf("expected completed job for compressible binary, got %s (%s)", doneBinJob.State, doneBinJob.ErrorDetails)
	}
	dlBin, _ := http.Get(ts.URL + "/api/v1/objects/" + binSummary.LogicalObject.ID)
	gotBin, _ := io.ReadAll(dlBin.Body)
	dlBin.Body.Close()
	if !bytes.Equal(gotBin, compBin) {
		t.Fatal("compressible binary round-trip mismatch")
	}

	// 4. Resource telemetry endpoint works
	resResp, err := http.Get(ts.URL + "/api/v1/system/resources")
	if err != nil || resResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/system/resources failed: err=%v status=%v", err, resResp.StatusCode)
	}
	resResp.Body.Close()
}

