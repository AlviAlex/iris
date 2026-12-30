package scheduler

import (
	"context"
	"errors"
	"fmt"
	"iris/internal/catalog"
	"iris/internal/controller"
	"iris/internal/integrity"
	"iris/internal/manifest"
	"log"
	"sync"
	"time"
)

// JobExecutor runs a single claimed optimization job.
// Returning (decisionJSON, skippedReason, nil) marks the job completed or skipped (if skippedReason != "").
// Returning a non-nil error triggers retry with backoff or permanent failure.
type JobExecutor interface {
	ExecuteOptimizationJob(ctx context.Context, job manifest.OptimizationJob, res controller.ResourceSnapshot) (decisionJSON string, skippedReason string, err error)
}

// Config configures the bounded background scheduler.
type Config struct {
	MaxConcurrentJobs       int
	GlobalMemoryBudgetBytes int64
	PerJobMemoryLimitBytes  int64
	PerJobTimeout           time.Duration
	LeaseDuration           time.Duration
	MaxAttempts             int
	PollInterval            time.Duration
	RetryBaseDelay          time.Duration
}

// Scheduler runs a bounded worker pool that executes background optimization jobs
// within global concurrency, memory budget, and per-job CPU/time limits.
type Scheduler struct {
	catalog  *catalog.Store
	monitor  *controller.Monitor
	executor JobExecutor
	cfg      Config
	workerID string

	wakeCh chan struct{}

	mu            sync.Mutex
	started       bool
	stopCancel    context.CancelFunc
	wg            sync.WaitGroup
	activeCancels map[string]context.CancelFunc
}

// New creates a new bounded Scheduler.
func New(cat *catalog.Store, executor JobExecutor, cfg Config) *Scheduler {
	if cfg.MaxConcurrentJobs <= 0 {
		cfg.MaxConcurrentJobs = 2
	}
	if cfg.GlobalMemoryBudgetBytes <= 0 {
		cfg.GlobalMemoryBudgetBytes = 256 << 20
	}
	if cfg.PerJobMemoryLimitBytes <= 0 {
		cfg.PerJobMemoryLimitBytes = 64 << 20
	}
	if cfg.PerJobTimeout <= 0 {
		cfg.PerJobTimeout = 120 * time.Second
	}
	if cfg.LeaseDuration <= 0 {
		cfg.LeaseDuration = 60 * time.Second
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 3
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 250 * time.Millisecond
	}
	if cfg.RetryBaseDelay <= 0 {
		cfg.RetryBaseDelay = 250 * time.Millisecond
	}

	id, _ := integrity.NewUUID()
	return &Scheduler{
		catalog:       cat,
		monitor:       controller.NewMonitor(cfg.MaxConcurrentJobs, cfg.GlobalMemoryBudgetBytes),
		executor:      executor,
		cfg:           cfg,
		workerID:      "worker-" + id[:8],
		wakeCh:        make(chan struct{}, 1),
		activeCancels: make(map[string]context.CancelFunc),
	}
}

// Monitor returns the underlying resource monitor for telemetry & controller decisions.
func (s *Scheduler) Monitor() *controller.Monitor {
	return s.monitor
}

// ResourceSnapshot returns a live snapshot including current pending queue count.
func (s *Scheduler) ResourceSnapshot(ctx context.Context) controller.ResourceSnapshot {
	pending, _ := s.catalog.CountPendingJobs(ctx)
	return s.monitor.Snapshot(pending)
}

// Start launches the background dispatch loop until Stop is called or ctx is cancelled.
func (s *Scheduler) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	s.stopCancel = cancel
	s.started = true
	s.mu.Unlock()

	s.wg.Add(1)
	go s.dispatchLoop(loopCtx)
}

// Stop signals the scheduler to stop accepting new jobs and waits for active workers to drain.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	if !s.started {
		s.mu.Unlock()
		return
	}
	cancel := s.stopCancel
	s.started = false
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

// Enqueue persists a new pending optimization job and wakes the dispatcher.
func (s *Scheduler) Enqueue(ctx context.Context, objectID, activeRepID string, expectedGeneration int64, requestedLevel string, priority int) (manifest.OptimizationJob, error) {
	jobID, err := integrity.NewUUID()
	if err != nil {
		return manifest.OptimizationJob{}, err
	}
	if priority <= 0 {
		priority = 50
	}
	now := time.Now().UTC()
	job := manifest.OptimizationJob{
		ID:                       jobID,
		LogicalObjectID:          objectID,
		State:                    manifest.JobPending,
		Priority:                 priority,
		RequestedLevel:           requestedLevel,
		AttemptCount:             0,
		MaxAttempts:              s.cfg.MaxAttempts,
		ExpectedObjectGeneration: activeRepID,
		ExpectedGeneration:       expectedGeneration,
		NextRunAt:                now,
		CreatedAt:                now,
		UpdatedAt:                now,
	}
	if err := s.catalog.EnqueueJob(ctx, job); err != nil {
		return manifest.OptimizationJob{}, err
	}
	s.Notify()
	return job, nil
}

// Cancel cancels a pending or running optimization job.
func (s *Scheduler) Cancel(ctx context.Context, jobID string) error {
	if err := s.catalog.CancelJob(ctx, jobID); err != nil {
		return err
	}
	s.mu.Lock()
	if cancel, ok := s.activeCancels[jobID]; ok {
		cancel()
	}
	s.mu.Unlock()
	return nil
}

// Notify wakes the dispatch loop immediately when new jobs arrive or slots free up.
func (s *Scheduler) Notify() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *Scheduler) dispatchLoop(ctx context.Context) {
	defer s.wg.Done()
	ticker := time.NewTicker(s.cfg.PollInterval)
	defer ticker.Stop()

	for {
		if ctx.Err() != nil {
			return
		}

		s.tryDispatchAvailable(ctx)

		select {
		case <-ctx.Done():
			return
		case <-s.wakeCh:
		case <-ticker.C:
		}
	}
}

func (s *Scheduler) tryDispatchAvailable(ctx context.Context) {
	reserveBytes := s.cfg.PerJobMemoryLimitBytes
	if reserveBytes > s.cfg.GlobalMemoryBudgetBytes {
		// Clamp reservation if configured per-job exceeds global, otherwise nothing could ever run.
		reserveBytes = s.cfg.GlobalMemoryBudgetBytes
	}

	for {
		if ctx.Err() != nil {
			return
		}
		// Check capacity without inflating activeJobs before verifying a queued job exists.
		if !s.monitor.CanReserve(reserveBytes) {
			return // Backpressure: concurrency or memory budget reached
		}

		job, err := s.catalog.ClaimNextJob(ctx, s.workerID, s.cfg.LeaseDuration)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				log.Printf("[IRIS scheduler] claim job error: %v", err)
			}
			return
		}
		if job == nil {
			return
		}
		if !s.monitor.TryReserve(reserveBytes) {
			return
		}

		s.wg.Add(1)
		go s.runClaimedJob(ctx, *job, reserveBytes)
	}
}

func (s *Scheduler) runClaimedJob(parentCtx context.Context, job manifest.OptimizationJob, reservedBytes int64) {
	defer s.wg.Done()
	defer func() {
		s.monitor.Release(reservedBytes)
		s.Notify()
	}()

	jobCtx, cancel := context.WithTimeout(parentCtx, s.cfg.PerJobTimeout)
	defer cancel()

	s.mu.Lock()
	s.activeCancels[job.ID] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.activeCancels, job.ID)
		s.mu.Unlock()
	}()

	snap := s.ResourceSnapshot(jobCtx)
	decisionJSON, skippedReason, err := s.executor.ExecuteOptimizationJob(jobCtx, job, snap)
	if err == nil {
		if skippedReason != "" {
			if skipErr := s.catalog.CompleteJobSkipped(parentCtx, job.ID, job.FencingToken, decisionJSON, skippedReason); skipErr != nil && !errors.Is(skipErr, catalog.ErrStaleFence) {
				log.Printf("[IRIS scheduler] complete skipped job %s: %v", job.ID, skipErr)
			}
		}
		return
	}

	// If job was explicitly cancelled, keep cancelled state cleanly.
	if current, gerr := s.catalog.GetJob(context.Background(), job.ID); gerr == nil && current.State == manifest.JobCancelled {
		return
	}

	// Exponential backoff retry for transient failures.
	delay := s.cfg.RetryBaseDelay * time.Duration(1<<(job.AttemptCount-1))
	if errors.Is(parentCtx.Err(), context.Canceled) {
		delay = 0 // Do not reschedule on server shutdown
	}
	if _, ferr := s.catalog.FailOrRetryJob(context.Background(), job.ID, job.FencingToken, decisionJSON, err.Error(), delay); ferr != nil && !errors.Is(ferr, catalog.ErrStaleFence) {
		log.Printf("[IRIS scheduler] fail/retry job %s: %v", job.ID, ferr)
	} else if !errors.Is(err, context.Canceled) {
		log.Printf("[IRIS scheduler] job %s attempt=%d failed: %v", job.ID, job.AttemptCount, fmt.Errorf("%w", err))
	}
}

