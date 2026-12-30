package scheduler_test

import (
	"context"
	"errors"
	"fmt"
	"iris/internal/catalog"
	"iris/internal/controller"
	"iris/internal/manifest"
	"iris/internal/scheduler"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mockExecutor struct {
	mu           sync.Mutex
	order        []string
	active       int32
	maxObserved  int32
	failAttempts int32
	blockCh      chan struct{}
	cat          *catalog.Store
}

func (m *mockExecutor) ExecuteOptimizationJob(ctx context.Context, job manifest.OptimizationJob, res controller.ResourceSnapshot) (string, string, error) {
	cur := atomic.AddInt32(&m.active, 1)
	defer atomic.AddInt32(&m.active, -1)

	for {
		prev := atomic.LoadInt32(&m.maxObserved)
		if cur <= prev || atomic.CompareAndSwapInt32(&m.maxObserved, prev, cur) {
			break
		}
	}

	if m.blockCh != nil {
		select {
		case <-m.blockCh:
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}

	m.mu.Lock()
	m.order = append(m.order, job.LogicalObjectID)
	m.mu.Unlock()

	if atomic.LoadInt32(&m.failAttempts) > 0 {
		atomic.AddInt32(&m.failAttempts, -1)
		return "", "", errors.New("transient simulated failure")
	}

	return `{"action":"passthrough"}`, "mock completed", nil
}

func seedDummyObject(t *testing.T, cat *catalog.Store, id string) {
	t.Helper()
	now := time.Now().UTC()
	obj := manifest.LogicalObject{
		ID:               id,
		LogicalKey:       "key-" + id,
		OriginalFilename: id + ".txt",
		ContentType:      "text/plain",
		DetectedFormat:   "txt",
		DetectedCategory: "text",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	rep := manifest.Representation{
		ID:                "rep-" + id,
		LogicalObjectID:   id,
		Engine:            "identity",
		Codec:             "none",
		CodecVersion:      "1",
		OriginalSize:      1024,
		StoredSize:        1024,
		OriginalSHA256:    "abc",
		StoredSHA256:      "abc",
		ReconstructedSHA256: "abc",
		State:             manifest.StateActive,
		PhysicalObjectKey: "objects/" + id + "/identity.bin",
		CreatedAt:         now,
	}
	if err := cat.CommitIdentityObject(context.Background(), obj, rep); err != nil {
		t.Fatalf("seed object %s: %v", id, err)
	}
}

func TestSchedulerConcurrencyMemoryBudgetRetryAndCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cat, err := catalog.Open(filepath.Join(t.TempDir(), "sched.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	for _, id := range []string{"obj-low", "obj-high", "obj-retry", "obj-cancel"} {
		seedDummyObject(t, cat, id)
	}

	// Global memory budget = 64 MiB, per-job limit = 64 MiB -> enforces max 1 active job even though MaxConcurrentJobs=4!
	exec := &mockExecutor{
		blockCh: make(chan struct{}),
		cat:     cat,
	}
	sched := scheduler.New(cat, exec, scheduler.Config{
		MaxConcurrentJobs:       4,
		GlobalMemoryBudgetBytes: 64 << 20,
		PerJobMemoryLimitBytes:  64 << 20,
		PerJobTimeout:           5 * time.Second,
		LeaseDuration:           10 * time.Second,
		MaxAttempts:             3,
		PollInterval:            20 * time.Millisecond,
		RetryBaseDelay:          20 * time.Millisecond,
	})

	// Enqueue low priority then high priority BEFORE starting so priority ordering is deterministic
	jobLow, err := sched.Enqueue(ctx, "obj-low", "rep-obj-low", 1, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	jobHigh, err := sched.Enqueue(ctx, "obj-high", "rep-obj-high", 1, "", 90)
	if err != nil {
		t.Fatal(err)
	}
	jobCancel, err := sched.Enqueue(ctx, "obj-cancel", "rep-obj-cancel", 1, "", 5)
	if err != nil {
		t.Fatal(err)
	}
	if err := sched.Cancel(ctx, jobCancel.ID); err != nil {
		t.Fatalf("Cancel pending job: %v", err)
	}

	sched.Start(ctx)
	defer sched.Stop()

	// Unblock jobs
	close(exec.blockCh)
	exec.blockCh = nil

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		j1, _ := cat.GetJob(ctx, jobLow.ID)
		j2, _ := cat.GetJob(ctx, jobHigh.ID)
		if j1.State == manifest.JobSkipped && j2.State == manifest.JobSkipped {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	if maxObs := atomic.LoadInt32(&exec.maxObserved); maxObs > 1 {
		t.Fatalf("memory budget violated: observed %d concurrent jobs, expected <= 1", maxObs)
	}

	exec.mu.Lock()
	order := append([]string(nil), exec.order...)
	exec.mu.Unlock()
	if len(order) != 2 || order[0] != "obj-high" || order[1] != "obj-low" {
		t.Fatalf("expected priority order [obj-high obj-low], got %v", order)
	}

	jc, _ := cat.GetJob(ctx, jobCancel.ID)
	if jc.State != manifest.JobCancelled {
		t.Fatalf("expected cancelled state, got %s", jc.State)
	}

	// Verify retry handling
	atomic.StoreInt32(&exec.failAttempts, 1)
	jobRetry, err := sched.Enqueue(ctx, "obj-retry", "rep-obj-retry", 1, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		jr, _ := cat.GetJob(ctx, jobRetry.ID)
		if jr.State == manifest.JobSkipped {
			if jr.AttemptCount != 2 {
				t.Fatalf("expected 2 attempts after 1 transient failure, got %d", jr.AttemptCount)
			}
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	jr, _ := cat.GetJob(ctx, jobRetry.ID)
	t.Fatalf("retry job did not complete cleanly; state=%s attempts=%d err=%s", jr.State, jr.AttemptCount, fmt.Sprint(jr.ErrorDetails))
}

