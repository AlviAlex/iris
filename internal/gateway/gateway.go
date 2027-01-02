package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iris/internal/catalog"
	brotlicodec "iris/internal/compression/brotli"
	"iris/internal/compression/generic"
	gzipcodec "iris/internal/compression/gzip"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/controller"
	"iris/internal/detector"
	"iris/internal/dispatcher"
	"iris/internal/engines/contract"
	imgengine "iris/internal/engines/image"
	"iris/internal/engines/text"
	videngine "iris/internal/engines/video"
	"iris/internal/integrity"
	"iris/internal/manifest"
	"iris/internal/recovery"
	"iris/internal/scheduler"
	"iris/internal/storage"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ErrRangeUnsupportedOnTransformed indicates byte-range reads are unsupported on compressed/transformed representations.
var ErrRangeUnsupportedOnTransformed = errors.New("byte-range requests are not supported for transformed representations")

// UploadInput specifies parameters and stream source for an object upload.
type UploadInput struct {
	Filename        string
	LogicalKey      string
	ContentType     string
	ExpectedSize    *int64 // Optional known byte length; nil means unknown/streaming
	OptimizeLevel   string // "", "auto", "none", "fast", "default", "better", "best"
	OptimizeMode    string // "", "async" (default when scheduler running), "sync", "none"
	ReplaceExisting bool   // True for PUT upsert semantics on matching logical_key
	Body            io.Reader
}

// OptimizationResult reports the outcome of a candidate representation attempt.
type OptimizationResult struct {
	ObjectSummary manifest.ObjectSummary `json:"object_summary"`
	Activated     bool                   `json:"activated"`
	Reason        string                 `json:"reason"`
	CandidateSize int64                  `json:"candidate_size,omitempty"`
	SavedBytes    int64                  `json:"saved_bytes,omitempty"`
	Decision      *controller.Decision   `json:"decision,omitempty"`
}

// ObjectDetail returns a logical object, its active representation, and full representation history.
type ObjectDetail struct {
	LogicalObject        manifest.LogicalObject    `json:"logical_object"`
	ActiveRepresentation *manifest.Representation  `json:"active_representation"`
	Representations      []manifest.Representation `json:"representations"`
}

// Gateway coordinates original-first ingestion, optimization scheduling, verified transitions, and retrieval.
type Gateway struct {
	store            storage.ObjectStore
	catalog          *catalog.Store
	detector         *detector.Registry
	codecs           *registry.Registry
	dispatcher       *dispatcher.Dispatcher
	controller       *controller.Controller
	integrity        *integrity.Service
	recovery         *recovery.Service
	scheduler        *scheduler.Scheduler
	schedulerStarted atomic.Bool
	schedCfg         scheduler.Config
	hmacKey          []byte
}

// New creates a Gateway with default Phase 3 resource-aware scheduler settings.
func New(store storage.ObjectStore, cat *catalog.Store) *Gateway {
	return NewWithSchedulerConfig(store, cat, scheduler.Config{
		MaxConcurrentJobs:       2,
		GlobalMemoryBudgetBytes: 256 << 20,
		PerJobMemoryLimitBytes:  64 << 20,
		PerJobTimeout:           120 * time.Second,
		LeaseDuration:           60 * time.Second,
		MaxAttempts:             3,
	})
}

// NewWithSchedulerConfig creates a Gateway with explicit scheduler resource budgets.
func NewWithSchedulerConfig(store storage.ObjectStore, cat *catalog.Store, schedCfg scheduler.Config) *Gateway {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	_ = codecs.Register(brotlicodec.New())
	_ = codecs.Register(gzipcodec.New())

	disp := dispatcher.New(
		text.New(codecs),
		imgengine.New(codecs),
		videngine.New(codecs),
		generic.New(codecs),
	)

	ephemeralKey := make([]byte, 32)
	_, _ = rand.Read(ephemeralKey)

	gw := &Gateway{
		store:      store,
		catalog:    cat,
		detector:   detector.NewRegistry(),
		codecs:     codecs,
		dispatcher: disp,
		controller: controller.NewWithDispatcher(store, disp),
		integrity:  integrity.NewService(),
		recovery:   recovery.New(cat, store),
		schedCfg:   schedCfg,
		hmacKey:    ephemeralKey,
	}
	gw.scheduler = scheduler.New(cat, gw, schedCfg)
	return gw
}

// SetManifestHMACKey configures the HMAC-SHA256 key used by Gateway to sign and verify manifests.
// Keys are never exposed to optimization workers or engines.
func (g *Gateway) SetManifestHMACKey(key []byte) {
	if len(key) > 0 {
		copied := make([]byte, len(key))
		copy(copied, key)
		g.hmacKey = copied
	}
}

// VerifyStoredManifest fetches a manifest from storage, verifies its HMAC-SHA256 signature,
// and validates its ordered transformation pipeline.
func (g *Gateway) VerifyStoredManifest(ctx context.Context, manifestKey string) (manifest.Manifest, error) {
	rc, _, err := g.store.GetStream(ctx, manifestKey)
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("fetch manifest %q: %w", manifestKey, err)
	}
	defer rc.Close()

	raw, err := io.ReadAll(io.LimitReader(rc, 4<<20))
	if err != nil {
		return manifest.Manifest{}, fmt.Errorf("read manifest %q: %w", manifestKey, err)
	}
	var m manifest.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return manifest.Manifest{}, fmt.Errorf("decode manifest %q: %w", manifestKey, err)
	}
	if err := manifest.VerifyManifest(m, g.hmacKey); err != nil {
		return manifest.Manifest{}, err
	}
	if err := manifest.ValidatePipeline(m); err != nil {
		return manifest.Manifest{}, err
	}
	return m, nil
}

// BackupCatalog writes a verified standalone SQLite catalog snapshot to destPath.
func (g *Gateway) BackupCatalog(ctx context.Context, destPath string) error {
	return g.catalog.Backup(ctx, destPath)
}

// StartScheduler launches the background optimization worker pool.
func (g *Gateway) StartScheduler(ctx context.Context) {
	g.scheduler.Start(ctx)
	g.schedulerStarted.Store(true)
}

// StopScheduler drains and stops the background optimization worker pool.
func (g *Gateway) StopScheduler() {
	g.schedulerStarted.Store(false)
	g.scheduler.Stop()
}

// SupportedFormats returns the registered format specifications from the detector registry.
func (g *Gateway) SupportedFormats() []detector.FormatSpec {
	return g.detector.SupportedFormats()
}

// ResourceSnapshot returns current CPU, memory budget, and worker-pool utilization.
func (g *Gateway) ResourceSnapshot(ctx context.Context) controller.ResourceSnapshot {
	return g.scheduler.ResourceSnapshot(ctx)
}

// ListJobs returns recent background optimization jobs.
func (g *Gateway) ListJobs(ctx context.Context, limit int) ([]manifest.OptimizationJob, error) {
	return g.catalog.ListJobs(ctx, limit)
}

// GetJob returns a single optimization job by ID.
func (g *Gateway) GetJob(ctx context.Context, jobID string) (manifest.OptimizationJob, error) {
	return g.catalog.GetJob(ctx, jobID)
}

// CancelJob cancels a pending or running optimization job.
func (g *Gateway) CancelJob(ctx context.Context, jobID string) error {
	return g.scheduler.Cancel(ctx, jobID)
}

// EnqueueOptimization schedules a background optimization job for an existing logical object.
func (g *Gateway) EnqueueOptimization(ctx context.Context, objectID, requestedLevel string) (manifest.OptimizationJob, error) {
	summary, err := g.catalog.GetObjectWithActive(ctx, objectID)
	if err != nil {
		return manifest.OptimizationJob{}, err
	}
	activeID := ""
	if summary.ActiveRepresentation != nil {
		activeID = summary.ActiveRepresentation.ID
	}
	priority := 50
	if summary.LogicalObject.DetectedCategory == string(detector.CategoryText) {
		priority = 65
	}
	return g.scheduler.Enqueue(ctx, objectID, activeID, summary.LogicalObject.Generation, requestedLevel, priority)
}

// Upload stores the unmodified original stream as an active identity representation first,
// then either enqueues a background optimization job (non-blocking) or runs inline if OptimizeMode=="sync".
func (g *Gateway) Upload(ctx context.Context, in UploadInput) (manifest.ObjectSummary, error) {
	if in.Body == nil {
		return manifest.ObjectSummary{}, fmt.Errorf("upload body cannot be nil")
	}

	filename := sanitizeFilename(in.Filename)
	contentTypeHint := strings.TrimSpace(in.ContentType)

	// Bounded format detection without consuming the stream.
	det, rewoundBody, err := g.detector.DetectStream(in.Body, filename, contentTypeHint)
	if err != nil {
		return manifest.ObjectSummary{}, fmt.Errorf("detect format: %w", err)
	}

	contentType := contentTypeHint
	if contentType == "" || contentType == "application/octet-stream" {
		if det.MIMEType != "" {
			contentType = det.MIMEType
		} else {
			contentType = "application/octet-stream"
		}
	}

	objectID, err := integrity.NewUUID()
	if err != nil {
		return manifest.ObjectSummary{}, err
	}
	repID, err := integrity.NewUUID()
	if err != nil {
		return manifest.ObjectSummary{}, err
	}

	logicalKey := strings.TrimSpace(in.LogicalKey)
	if logicalKey == "" {
		logicalKey = fmt.Sprintf("%s/%s", objectID, filename)
	}

	physicalKey := fmt.Sprintf("objects/%s/%s/identity.bin", objectID, repID)
	manifestKey := fmt.Sprintf("manifests/%s/%s.json", objectID, repID)

	hasher := integrity.NewCountingHasher(rewoundBody)
	var sizeHint int64 = -1
	if in.ExpectedSize != nil && *in.ExpectedSize >= 0 {
		sizeHint = *in.ExpectedSize
	}

	putInfo, err := g.store.PutStream(ctx, physicalKey, hasher, sizeHint, contentType)
	if err != nil {
		return manifest.ObjectSummary{}, fmt.Errorf("store identity object: %w", err)
	}

	originalSize := hasher.BytesRead()
	originalSHA := hasher.SumHex()

	if putInfo.Size != originalSize {
		_ = g.store.Delete(context.Background(), physicalKey)
		return manifest.ObjectSummary{}, fmt.Errorf("stored size mismatch: streamed %d bytes, store recorded %d bytes", originalSize, putInfo.Size)
	}

	// Post-write read-back verification via Shared Integrity Service before catalog commit.
	if _, err := g.integrity.VerifyStoredObject(ctx, g.store, physicalKey, originalSize, originalSHA); err != nil {
		_ = g.store.Delete(context.Background(), physicalKey)
		return manifest.ObjectSummary{}, fmt.Errorf("post-write identity verification failed: %w", err)
	}

	now := time.Now().UTC()
	params := map[string]string{"mode": "identity"}
	chosenEngine := "identity"
	chosenCodec := "none"
	chosenCodecVersion := "1"
	chosenStoredSize := putInfo.Size
	chosenStoredSHA := originalSHA
	chosenPhysicalKey := physicalKey
	chosenPipeline := []manifest.PipelineStage{
		{
			StageID:              "S1",
			Engine:               "identity",
			TransformationID:     "identity",
			CodecID:              "none",
			CodecVersion:         "1",
			EncoderSettings:      params,
			InputFormat:          det.Format,
			OutputFormat:         det.Format,
			InputSize:            originalSize,
			OutputSize:           putInfo.Size,
			DecoderRequirements:  "none",
			VersionCompatibility: "1.0",
		},
	}
	deduplicatedOptimized := false

	// Content-addressed physical deduplication: reuse existing verified blob/representation matching exact SHA-256 + length.
	if reuse, rerr := g.catalog.FindReusableRepresentationByOriginalSHA(ctx, originalSHA, originalSize); rerr == nil && reuse != nil && reuse.PhysicalObjectKey != "" && reuse.PhysicalObjectKey != physicalKey {
		if _, verr := g.integrity.VerifyStoredObject(ctx, g.store, reuse.PhysicalObjectKey, reuse.StoredSize, reuse.StoredSHA256); verr == nil {
			canReuse := true
			if reuse.Engine != "identity" && reuse.ManifestKey != "" {
				if prevMan, merr := g.VerifyStoredManifest(ctx, reuse.ManifestKey); merr == nil && len(prevMan.Pipeline) > 0 {
					chosenPipeline = prevMan.Pipeline
					chosenEngine = reuse.Engine
					chosenCodec = reuse.Codec
					chosenCodecVersion = reuse.CodecVersion
					chosenStoredSize = reuse.StoredSize
					chosenStoredSHA = reuse.StoredSHA256
					deduplicatedOptimized = true
					params = make(map[string]string, len(reuse.EncoderParameters)+2)
					for k, v := range reuse.EncoderParameters {
						params[k] = v
					}
					params["deduplicated"] = "true"
					params["deduplicated_from_rep"] = reuse.ID
				} else {
					canReuse = false
				}
			} else {
				params["deduplicated"] = "true"
				params["deduplicated_from_rep"] = reuse.ID
			}
			if canReuse {
				chosenPhysicalKey = reuse.PhysicalObjectKey
				_ = g.store.Delete(context.Background(), physicalKey)
			}
		}
	}

	m := manifest.Manifest{
		SchemaVersion:       "2.0",
		RepresentationID:    repID,
		LogicalObjectID:     objectID,
		LogicalKey:          logicalKey,
		OriginalFilename:    filename,
		ContentType:         contentType,
		Engine:              chosenEngine,
		Codec:               chosenCodec,
		CodecVersion:        chosenCodecVersion,
		EncoderParameters:   params,
		OriginalSize:        originalSize,
		StoredSize:          chosenStoredSize,
		OriginalSHA256:      originalSHA,
		StoredSHA256:        chosenStoredSHA,
		ReconstructedSHA256: originalSHA,
		PhysicalObjectKey:   chosenPhysicalKey,
		Pipeline:            chosenPipeline,
		CreatedAt:           now,
	}
	if err := manifest.SignManifest(&m, g.hmacKey); err != nil {
		if chosenPhysicalKey == physicalKey {
			_ = g.store.Delete(context.Background(), physicalKey)
		}
		return manifest.ObjectSummary{}, fmt.Errorf("sign identity manifest: %w", err)
	}

	manifestBytes, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		if chosenPhysicalKey == physicalKey {
			_ = g.store.Delete(context.Background(), physicalKey)
		}
		return manifest.ObjectSummary{}, fmt.Errorf("marshal manifest: %w", err)
	}

	if _, err := g.store.PutStream(ctx, manifestKey, bytes.NewReader(manifestBytes), int64(len(manifestBytes)), "application/json"); err != nil {
		if chosenPhysicalKey == physicalKey {
			_ = g.store.Delete(context.Background(), physicalKey)
		}
		return manifest.ObjectSummary{}, fmt.Errorf("store manifest: %w", err)
	}

	obj := manifest.LogicalObject{
		ID:                     objectID,
		LogicalKey:             logicalKey,
		OriginalFilename:       filename,
		ContentType:            contentType,
		DetectedFormat:         det.Format,
		DetectedCategory:       string(det.Category),
		Generation:             1,
		ActiveRepresentationID: repID,
		CreatedAt:              now,
		UpdatedAt:              now,
	}

	rep := manifest.Representation{
		ID:                  repID,
		LogicalObjectID:     objectID,
		Engine:              chosenEngine,
		Codec:               chosenCodec,
		CodecVersion:        chosenCodecVersion,
		EncoderParameters:   params,
		OriginalSize:        originalSize,
		StoredSize:          chosenStoredSize,
		OriginalSHA256:      originalSHA,
		StoredSHA256:        chosenStoredSHA,
		ReconstructedSHA256: originalSHA,
		State:               manifest.StateActive,
		PhysicalObjectKey:   chosenPhysicalKey,
		ManifestKey:         manifestKey,
		CreatedAt:           now,
	}

	var staleKeys []string
	if in.ReplaceExisting {
		// Cancel any active jobs on the existing logical_key before replacing it.
		if existing, gerr := g.catalog.GetObjectByLogicalKey(ctx, logicalKey); gerr == nil {
			if jobs, jerr := g.catalog.ListJobsByObject(ctx, existing.LogicalObject.ID); jerr == nil {
				for _, j := range jobs {
					if j.State == manifest.JobPending || j.State == manifest.JobRunning {
						_ = g.scheduler.Cancel(ctx, j.ID)
					}
				}
			}
		}
		staleKeys, err = g.catalog.UpsertIdentityObject(ctx, obj, rep)
	} else {
		err = g.catalog.CommitIdentityObject(ctx, obj, rep)
	}
	if err != nil {
		_ = g.store.Delete(context.Background(), physicalKey)
		_ = g.store.Delete(context.Background(), manifestKey)
		return manifest.ObjectSummary{}, fmt.Errorf("commit catalog: %w", err)
	}
	for _, k := range staleKeys {
		g.safeDeletePhysicalKey(context.Background(), k, "", obj.ID)
	}

	summary := manifest.ObjectSummary{
		LogicalObject:        obj,
		ActiveRepresentation: &rep,
	}

	if deduplicatedOptimized {
		return summary, nil
	}

	mode := strings.ToLower(strings.TrimSpace(in.OptimizeMode))
	level := strings.ToLower(strings.TrimSpace(in.OptimizeLevel))
	if level == "none" || mode == "none" {
		return summary, nil
	}

	// Synchronous optimization when explicitly requested (e.g., Phase 2 sync compatibility).
	if mode == "sync" {
		if route := g.dispatcher.Route(det); route.Engine != nil {
			optRes, optErr := g.OptimizeObject(ctx, objectID, in.OptimizeLevel)
			if optErr == nil && optRes.Activated {
				return optRes.ObjectSummary, nil
			}
		}
		return summary, nil
	}

	// Default non-blocking behavior when scheduler is active (or explicitly requested async):
	// Queue optimization in SQLite and return identity immediately.
	if mode == "async" || g.schedulerStarted.Load() {
		priority := 50
		if det.TextEligible {
			priority = 65
		}
		job, err := g.scheduler.Enqueue(ctx, objectID, repID, 1, in.OptimizeLevel, priority)
		if err == nil {
			summary.OptimizationJob = &job
		}
	}

	return summary, nil
}

// ExecuteOptimizationJob implements scheduler.JobExecutor for background optimization jobs.
func (g *Gateway) ExecuteOptimizationJob(ctx context.Context, job manifest.OptimizationJob, res controller.ResourceSnapshot) (string, string, error) {
	detail, err := g.GetMetadata(ctx, job.LogicalObjectID)
	if err != nil {
		return "", "", err
	}

	identityRep := findIdentityRepresentation(detail.Representations)
	if identityRep == nil {
		return "", "", fmt.Errorf("object %s has no identity representation", job.LogicalObjectID)
	}

	det := g.detectionForObject(detail.LogicalObject)
	hist, _ := g.catalog.GetFormatHistory(ctx, detail.LogicalObject.DetectedFormat)

	decision, err := g.controller.Decide(ctx, controller.DecisionInput{
		Object:         detail.LogicalObject,
		IdentityRep:    *identityRep,
		Detection:      det,
		History:        hist,
		Resources:      res,
		RequestedLevel: job.RequestedLevel,
		PerJobMemLimit: g.schedCfg.PerJobMemoryLimitBytes,
		PerJobTimeout:  int(g.schedCfg.PerJobTimeout.Seconds()),
	})
	if err != nil {
		return "", "", err
	}

	decBytes, _ := json.Marshal(decision)
	decisionJSON := string(decBytes)

	if decision.Action == controller.ActionPassthrough {
		return decisionJSON, decision.Reason, nil
	}

	candRep, candManifestBytes, candManifestKey, skippedReason, err := g.selectBestVerifiedCandidate(ctx, detail.LogicalObject, *identityRep, &decision)
	decBytes, _ = json.Marshal(decision)
	decisionJSON = string(decBytes)
	if err != nil {
		return decisionJSON, "", err
	}
	if skippedReason != "" {
		return decisionJSON, skippedReason, nil
	}

	if _, err := g.store.PutStream(ctx, candManifestKey, bytes.NewReader(candManifestBytes), int64(len(candManifestBytes)), "application/json"); err != nil {
		_ = g.store.Delete(context.Background(), candRep.PhysicalObjectKey)
		return decisionJSON, "", fmt.Errorf("store candidate manifest: %w", err)
	}

	if err := g.catalog.ActivateCandidateWithFence(ctx, job.ID, job.FencingToken, decisionJSON, candRep); err != nil {
		_ = g.store.Delete(context.Background(), candRep.PhysicalObjectKey)
		_ = g.store.Delete(context.Background(), candManifestKey)
		return decisionJSON, "", err
	}

	if detail.LogicalObject.DetectedCategory == string(detector.CategoryText) {
		_, _ = g.MaybeAutoTrainDictionary(ctx, detail.LogicalObject.DetectedFormat)
	}

	return decisionJSON, "", nil
}

// OptimizeText synchronously optimizes an object through the Dispatcher, Controller, and Verification Gate.
// Kept as an exported alias for backwards compatibility; callers route cleanly through OptimizeObject.
func (g *Gateway) OptimizeText(ctx context.Context, objectID string, level string) (OptimizationResult, error) {
	return g.OptimizeObject(ctx, objectID, level)
}

// OptimizeObject synchronously evaluates an object via Analyzer -> Dispatcher -> Engine -> Controller -> Integrity Service.
func (g *Gateway) OptimizeObject(ctx context.Context, objectID string, level string) (OptimizationResult, error) {
	detail, err := g.GetMetadata(ctx, objectID)
	if err != nil {
		return OptimizationResult{}, err
	}

	identityRep := findIdentityRepresentation(detail.Representations)
	if identityRep == nil {
		return OptimizationResult{}, fmt.Errorf("object %s has no identity representation", objectID)
	}

	det := g.detectionForObject(detail.LogicalObject)
	route := g.dispatcher.Route(det)
	if route.Engine == nil && strings.TrimSpace(level) == "" {
		return OptimizationResult{
			ObjectSummary: manifest.ObjectSummary{
				LogicalObject:        detail.LogicalObject,
				ActiveRepresentation: detail.ActiveRepresentation,
			},
			Activated: false,
			Reason:    route.Reason,
		}, nil
	}

	hist, _ := g.catalog.GetFormatHistory(ctx, detail.LogicalObject.DetectedFormat)
	snap := g.scheduler.ResourceSnapshot(ctx)

	decision, err := g.controller.Decide(ctx, controller.DecisionInput{
		Object:         detail.LogicalObject,
		IdentityRep:    *identityRep,
		Detection:      det,
		History:        hist,
		Resources:      snap,
		RequestedLevel: level,
		PerJobMemLimit: g.schedCfg.PerJobMemoryLimitBytes,
		PerJobTimeout:  int(g.schedCfg.PerJobTimeout.Seconds()),
	})
	if err != nil {
		return OptimizationResult{}, err
	}

	if decision.Action == controller.ActionPassthrough {
		return OptimizationResult{
			ObjectSummary: manifest.ObjectSummary{
				LogicalObject:        detail.LogicalObject,
				ActiveRepresentation: detail.ActiveRepresentation,
			},
			Activated: false,
			Reason:    decision.Reason,
			Decision:  &decision,
		}, nil
	}

	candRep, candManifestBytes, candManifestKey, skippedReason, err := g.selectBestVerifiedCandidate(ctx, detail.LogicalObject, *identityRep, &decision)
	if err != nil {
		return OptimizationResult{}, err
	}
	if skippedReason != "" {
		return OptimizationResult{
			ObjectSummary: manifest.ObjectSummary{
				LogicalObject:        detail.LogicalObject,
				ActiveRepresentation: detail.ActiveRepresentation,
			},
			Activated: false,
			Reason:    skippedReason,
			Decision:  &decision,
		}, nil
	}

	if _, err := g.store.PutStream(ctx, candManifestKey, bytes.NewReader(candManifestBytes), int64(len(candManifestBytes)), "application/json"); err != nil {
		_ = g.store.Delete(context.Background(), candRep.PhysicalObjectKey)
		return OptimizationResult{}, fmt.Errorf("store candidate manifest: %w", err)
	}

	if err := g.catalog.ActivateCandidateWithCAS(ctx, detail.LogicalObject.Generation, candRep); err != nil {
		_ = g.store.Delete(context.Background(), candRep.PhysicalObjectKey)
		_ = g.store.Delete(context.Background(), candManifestKey)
		return OptimizationResult{}, fmt.Errorf("activate verified candidate: %w", err)
	}

	updatedSummary, err := g.catalog.GetObjectWithActive(ctx, objectID)
	if err != nil {
		return OptimizationResult{}, err
	}

	return OptimizationResult{
		ObjectSummary: updatedSummary,
		Activated:     true,
		Reason:        decision.Reason,
		CandidateSize: candRep.StoredSize,
		SavedBytes:    identityRep.OriginalSize - candRep.StoredSize,
		Decision:      &decision,
	}, nil
}

// selectBestVerifiedCandidate executes up to decision.MaxTrials bounded candidates supplied by the
// responsible Engine/Capability, verifies exact byte reconstruction on each via Shared Integrity Service,
// accounts for complete size including sidecars, activates only the strictly smallest candidate, and cleans up losers.
func (g *Gateway) selectBestVerifiedCandidate(
	ctx context.Context,
	obj manifest.LogicalObject,
	identityRep manifest.Representation,
	decision *controller.Decision,
) (manifest.Representation, []byte, string, string, error) {
	plan := decision.CandidatePlan
	if len(plan) == 0 {
		plan = []contract.CandidateSpec{
			{
				Engine: decision.Engine,
				Codec:  decision.Algorithm,
				Level:  decision.Level,
			},
		}
	}
	limit := decision.MaxTrials
	if limit <= 0 || limit > len(plan) {
		limit = len(plan)
	}

	var (
		bestRep         manifest.Representation
		bestManBytes    []byte
		bestManKey      string
		hasBest         bool
		lastSkipReason  string
		lastErr         error
	)

	for i := 0; i < limit; i++ {
		spec := plan[i]
		lvl := spec.Level
		if lvl == "" {
			lvl = decision.Level
		}
		candRep, candManBytes, candManKey, skippedReason, err := g.buildVerifiedCandidate(
			ctx, obj, identityRep, spec.Engine, spec.Codec, lvl, decision.MemoryBudgetBytes,
		)
		if err != nil {
			lastErr = err
			continue
		}
		if skippedReason != "" {
			lastSkipReason = skippedReason
			continue
		}

		outcome, outcomeReason := controller.EvaluateCandidateSize(identityRep.OriginalSize, candRep.StoredSize, 0, 0)
		if outcome != controller.OutcomeAcceptCandidate {
			_ = g.store.Delete(context.Background(), candRep.PhysicalObjectKey)
			lastSkipReason = outcomeReason
			continue
		}

		if !hasBest || candRep.StoredSize < bestRep.StoredSize {
			if hasBest {
				_ = g.store.Delete(context.Background(), bestRep.PhysicalObjectKey)
			}
			bestRep = candRep
			bestManBytes = candManBytes
			bestManKey = candManKey
			hasBest = true
		} else {
			_ = g.store.Delete(context.Background(), candRep.PhysicalObjectKey)
		}
	}

	if hasBest {
		decision.Engine = bestRep.Engine
		decision.Algorithm = bestRep.Codec
		decision.Outcome = controller.OutcomeAcceptCandidate
		return bestRep, bestManBytes, bestManKey, "", nil
	}
	if lastSkipReason != "" {
		decision.Outcome = controller.OutcomeIdentityBetter
		return manifest.Representation{}, nil, "", lastSkipReason, nil
	}
	if lastErr != nil {
		return manifest.Representation{}, nil, "", "", lastErr
	}
	decision.Outcome = controller.OutcomeIdentityBetter
	return manifest.Representation{}, nil, "", "no beneficial candidate found; keeping identity", nil
}

func (g *Gateway) buildVerifiedCandidate(
	ctx context.Context,
	obj manifest.LogicalObject,
	identityRep manifest.Representation,
	engineName string,
	codecName string,
	level string,
	memBudget int64,
) (manifest.Representation, []byte, string, string, error) {
	if identityRep.OriginalSize == 0 {
		return manifest.Representation{}, nil, "", "empty object (0 bytes) retained as identity", nil
	}

	eng, ok := g.dispatcher.ResolveEngine(engineName)
	if !ok {
		return manifest.Representation{}, nil, "", "", fmt.Errorf("unknown processing engine %q", engineName)
	}

	origStream, _, err := g.store.GetStream(ctx, identityRep.PhysicalObjectKey)
	if err != nil {
		return manifest.Representation{}, nil, "", "", fmt.Errorf("read identity representation: %w", err)
	}
	defer origStream.Close()

	tmpFile, err := os.CreateTemp("", "iris-cand-*.bin")
	if err != nil {
		return manifest.Representation{}, nil, "", "", fmt.Errorf("create candidate scratch file: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}()

	candHasher := sha256.New()
	candWriter := io.MultiWriter(tmpFile, candHasher)

	var spec contract.CandidateSpec
	spec = contract.CandidateSpec{
		Engine: engineName,
		Codec:  codecName,
		Level:  level,
	}
	var dictBytes []byte
	if engineName == "text" && codecName == "zstd" {
		if dictRec, derr := g.catalog.GetLatestDictionaryForFormat(ctx, obj.DetectedFormat); derr == nil && dictRec != nil {
			dep := dictRec.ToDep()
			loaded, lerr := g.loadVerifiedDictionary(ctx, dep)
			if lerr != nil {
				return manifest.Representation{}, nil, "", "", fmt.Errorf("load dictionary %s: %w", dictRec.ID, lerr)
			}
			dictBytes = loaded
			spec.DictionaryRef = &dep
			spec.DictionaryBytes = loaded
		}
	}
	budget := contract.ResourceBudget{
		MaxMemoryBytes:    memBudget,
		CPUTimeoutSeconds: int(g.schedCfg.PerJobTimeout.Seconds()),
	}
	stageOut, err := eng.Compress(ctx, spec, origStream, candWriter, budget)
	if err != nil {
		if errors.Is(err, contract.ErrUnsupportedVariant) {
			return manifest.Representation{}, nil, "", fmt.Sprintf("candidate skipped (%s): %v", codecName, err), nil
		}
		return manifest.Representation{}, nil, "", "", fmt.Errorf("compression failed: %w", err)
	}

	stat, err := tmpFile.Stat()
	if err != nil {
		return manifest.Representation{}, nil, "", "", fmt.Errorf("stat candidate scratch file: %w", err)
	}
	candidateSize := stat.Size()
	storedSHA := hex.EncodeToString(candHasher.Sum(nil))

	// Size gate: reject if candidate is not strictly smaller than original.
	if candidateSize >= identityRep.OriginalSize {
		return manifest.Representation{}, nil, "", fmt.Sprintf("candidate size (%d bytes) >= original size (%d bytes); keeping identity", candidateSize, identityRep.OriginalSize), nil
	}

	candRepID, err := integrity.NewUUID()
	if err != nil {
		return manifest.Representation{}, nil, "", "", err
	}
	candPhysicalKey := fmt.Sprintf("objects/%s/%s/%s.bin", obj.ID, candRepID, stageOut.Codec)
	candManifestKey := fmt.Sprintf("manifests/%s/%s.json", obj.ID, candRepID)

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return manifest.Representation{}, nil, "", "", fmt.Errorf("rewind candidate scratch file: %w", err)
	}
	putInfo, err := g.store.PutStream(ctx, candPhysicalKey, tmpFile, candidateSize, "application/octet-stream")
	if err != nil {
		return manifest.Representation{}, nil, "", "", fmt.Errorf("store candidate representation: %w", err)
	}
	if putInfo.Size != candidateSize {
		_ = g.store.Delete(context.Background(), candPhysicalKey)
		return manifest.Representation{}, nil, "", "", fmt.Errorf("candidate stored size mismatch: wrote %d, store recorded %d", candidateSize, putInfo.Size)
	}

	// Mandatory read-back and byte-exact verification gate via Shared Integrity Service.
	var maxWin uint64
	if memBudget > 0 {
		maxWin = uint64(memBudget)
	}
	ev, err := g.integrity.VerifyCandidate(
		ctx,
		g.store,
		candPhysicalKey,
		candidateSize,
		storedSHA,
		identityRep.OriginalSize,
		identityRep.OriginalSHA256,
		func(dctx context.Context, src io.Reader, dst io.Writer) error {
			return eng.Decompress(dctx, stageOut.Codec, src, dst, contract.DecodeLimits{
				MaxDecompressedBytes: identityRep.OriginalSize,
				MaxDecoderWindow:     maxWin,
				DictionaryBytes:      dictBytes,
			})
		},
	)
	if err != nil {
		_ = g.store.Delete(context.Background(), candPhysicalKey)
		return manifest.Representation{}, nil, "", "", fmt.Errorf("candidate verification failed (identity retained): %w", err)
	}
	reconstructedSHA := ev.ReconstructedSHA256

	now := time.Now().UTC()
	m := manifest.Manifest{
		SchemaVersion:       "2.0",
		RepresentationID:    candRepID,
		LogicalObjectID:     obj.ID,
		LogicalKey:          obj.LogicalKey,
		OriginalFilename:    obj.OriginalFilename,
		ContentType:         obj.ContentType,
		Engine:              stageOut.Engine,
		Codec:               stageOut.Codec,
		CodecVersion:        stageOut.CodecVersion,
		EncoderParameters:   stageOut.EncoderSettings,
		OriginalSize:        identityRep.OriginalSize,
		StoredSize:          candidateSize,
		OriginalSHA256:      identityRep.OriginalSHA256,
		StoredSHA256:        storedSHA,
		ReconstructedSHA256: reconstructedSHA,
		PhysicalObjectKey:   candPhysicalKey,
		Pipeline: []manifest.PipelineStage{
			{
				StageID:              "S1",
				Engine:               stageOut.Engine,
				TransformationID:     stageOut.TransformationID,
				CodecID:              stageOut.Codec,
				CodecVersion:         stageOut.CodecVersion,
				EncoderSettings:      stageOut.EncoderSettings,
				InputFormat:          obj.DetectedFormat,
				OutputFormat:         stageOut.OutputFormat,
				InputSize:            identityRep.OriginalSize,
				OutputSize:           candidateSize,
				DecoderRequirements:  stageOut.DecoderRequirements,
				DictionaryDeps:       stageOut.DictionaryDeps,
				VersionCompatibility: "2.0",
			},
		},
		CreatedAt: now,
	}
	if err := manifest.SignManifest(&m, g.hmacKey); err != nil {
		_ = g.store.Delete(context.Background(), candPhysicalKey)
		return manifest.Representation{}, nil, "", "", fmt.Errorf("sign candidate manifest: %w", err)
	}

	manifestBytes, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		_ = g.store.Delete(context.Background(), candPhysicalKey)
		return manifest.Representation{}, nil, "", "", fmt.Errorf("marshal candidate manifest: %w", err)
	}

	candRep := manifest.Representation{
		ID:                  candRepID,
		LogicalObjectID:     obj.ID,
		Engine:              stageOut.Engine,
		Codec:               stageOut.Codec,
		CodecVersion:        stageOut.CodecVersion,
		EncoderParameters:   stageOut.EncoderSettings,
		OriginalSize:        identityRep.OriginalSize,
		StoredSize:          candidateSize,
		OriginalSHA256:      identityRep.OriginalSHA256,
		StoredSHA256:        storedSHA,
		ReconstructedSHA256: reconstructedSHA,
		State:               manifest.StateActive,
		PhysicalObjectKey:   candPhysicalKey,
		ManifestKey:         candManifestKey,
		CreatedAt:           now,
	}

	return candRep, manifestBytes, candManifestKey, "", nil
}

func (g *Gateway) detectionForObject(obj manifest.LogicalObject) detector.DetectionResult {
	spec, ok := g.detector.LookupFormat(obj.DetectedFormat)
	if ok {
		outcome, reason := g.detector.OutcomeForFormat(spec.ID, spec.Category)
		return detector.DetectionResult{
			Outcome:       outcome,
			OutcomeReason: reason,
			Format:        spec.ID,
			Category:      spec.Category,
			MIMEType:      spec.MIMEType,
			PreCompressed: spec.PreCompressed,
			TextEligible:  spec.Category == detector.CategoryText,
		}
	}
	cat := detector.Category(obj.DetectedCategory)
	outcome, reason := g.detector.OutcomeForFormat(obj.DetectedFormat, cat)
	return detector.DetectionResult{
		Outcome:       outcome,
		OutcomeReason: reason,
		Format:        obj.DetectedFormat,
		Category:      cat,
		MIMEType:      obj.ContentType,
		PreCompressed: false,
		TextEligible:  obj.DetectedCategory == string(detector.CategoryText),
	}
}

// Download streams the active representation to dst, decompressing if needed and strictly verifying SHA-256.
func (g *Gateway) Download(ctx context.Context, objectID string, dst io.Writer) (manifest.ObjectSummary, error) {
	summary, rc, err := g.OpenDownload(ctx, objectID)
	if err != nil {
		return manifest.ObjectSummary{}, err
	}
	defer rc.Close()

	if _, err := io.Copy(dst, rc); err != nil {
		return manifest.ObjectSummary{}, fmt.Errorf("stream verified download: %w", err)
	}
	return summary, nil
}

// OpenDownload returns the object metadata and a streaming ReadCloser that reconstructs
// the exact original bytes and verifies exact byte count and SHA-256 when EOF is reached.
func (g *Gateway) OpenDownload(ctx context.Context, objectID string) (manifest.ObjectSummary, io.ReadCloser, error) {
	summary, err := g.catalog.GetObjectWithActive(ctx, objectID)
	if err != nil {
		return manifest.ObjectSummary{}, nil, err
	}
	rep := summary.ActiveRepresentation
	if rep == nil {
		return manifest.ObjectSummary{}, nil, fmt.Errorf("object %s has no active representation", objectID)
	}

	rc, _, err := g.store.GetStream(ctx, rep.PhysicalObjectKey)
	if err != nil {
		return manifest.ObjectSummary{}, nil, fmt.Errorf("open physical object %q: %w", rep.PhysicalObjectKey, err)
	}

	lease, lerr := g.catalog.AcquireReadLease(ctx, rep.ID, summary.LogicalObject.ID, rep.PhysicalObjectKey, "gateway-download", 10*time.Minute)
	if lerr != nil {
		_ = rc.Close()
		return manifest.ObjectSummary{}, nil, fmt.Errorf("acquire read lease: %w", lerr)
	}
	releaseLease := func() {
		_ = g.catalog.ReleaseReadLease(context.Background(), lease.LeaseID)
	}

	if rep.Engine == "identity" && rep.Codec == "none" {
		vrc := g.integrity.NewVerifyingReader(rc, rep.OriginalSize, rep.OriginalSHA256, nil)
		return summary, &leaseReleasingReader{ReadCloser: vrc, onClose: releaseLease}, nil
	}

	if eng, ok := g.dispatcher.ResolveEngine(rep.Engine); ok {
		var dictBytes []byte
		if rep.EncoderParameters["dict_id"] != "" || rep.EncoderParameters["dict"] == "true" {
			if rep.ManifestKey == "" {
				releaseLease()
				_ = rc.Close()
				return manifest.ObjectSummary{}, nil, fmt.Errorf("dictionary-encoded representation %s missing manifest_key", rep.ID)
			}
			m, merr := g.VerifyStoredManifest(ctx, rep.ManifestKey)
			if merr != nil {
				releaseLease()
				_ = rc.Close()
				return manifest.ObjectSummary{}, nil, fmt.Errorf("verify dictionary manifest: %w", merr)
			}
			for _, st := range m.Pipeline {
				for _, dep := range st.DictionaryDeps {
					loaded, lerr := g.loadVerifiedDictionary(ctx, dep)
					if lerr != nil {
						releaseLease()
						_ = rc.Close()
						return manifest.ObjectSummary{}, nil, fmt.Errorf("verify dictionary dependency %s: %w", dep.ID, lerr)
					}
					dictBytes = loaded
					break
				}
				if len(dictBytes) > 0 {
					break
				}
			}
			if len(dictBytes) == 0 {
				releaseLease()
				_ = rc.Close()
				return manifest.ObjectSummary{}, nil, fmt.Errorf("representation %s flagged dictionary usage but manifest lacks dictionary_deps", rep.ID)
			}
		}

		pr, pw := io.Pipe()
		decodeCtx, cancel := context.WithCancel(ctx)

		go func() {
			defer rc.Close()
			storedHasher := integrity.NewCountingHasher(rc)
			err := eng.Decompress(decodeCtx, rep.Codec, storedHasher, pw, contract.DecodeLimits{
				MaxDecompressedBytes: rep.OriginalSize,
				DictionaryBytes:      dictBytes,
			})
			if err != nil {
				_ = pw.CloseWithError(fmt.Errorf("decode %s/%s: %w", rep.Engine, rep.Codec, err))
				return
			}
			if _, drainErr := io.Copy(io.Discard, storedHasher); drainErr != nil {
				_ = pw.CloseWithError(drainErr)
				return
			}
			if rep.StoredSHA256 != "" && storedHasher.SumHex() != rep.StoredSHA256 {
				_ = pw.CloseWithError(fmt.Errorf("stored representation SHA-256 mismatch"))
				return
			}
			_ = pw.Close()
		}()

		vrc := g.integrity.NewVerifyingReader(pr, rep.OriginalSize, rep.OriginalSHA256, cancel)
		return summary, &leaseReleasingReader{ReadCloser: vrc, onClose: releaseLease}, nil
	}

	releaseLease()
	_ = rc.Close()
	return manifest.ObjectSummary{}, nil, fmt.Errorf("unsupported representation engine %q/%q", rep.Engine, rep.Codec)
}

// GetMetadata fetches a logical object, its active representation, and representation history.
func (g *Gateway) GetMetadata(ctx context.Context, objectID string) (ObjectDetail, error) {
	summary, err := g.catalog.GetObjectWithActive(ctx, objectID)
	if err != nil {
		return ObjectDetail{}, err
	}
	reps, err := g.catalog.ListRepresentations(ctx, objectID)
	if err != nil {
		return ObjectDetail{}, err
	}
	return ObjectDetail{
		LogicalObject:        summary.LogicalObject,
		ActiveRepresentation: summary.ActiveRepresentation,
		Representations:      reps,
	}, nil
}

// GetMetadataByLogicalKey looks up an object by its unique logical_key.
func (g *Gateway) GetMetadataByLogicalKey(ctx context.Context, logicalKey string) (ObjectDetail, error) {
	summary, err := g.catalog.GetObjectByLogicalKey(ctx, logicalKey)
	if err != nil {
		return ObjectDetail{}, err
	}
	reps, err := g.catalog.ListRepresentations(ctx, summary.LogicalObject.ID)
	if err != nil {
		return ObjectDetail{}, err
	}
	return ObjectDetail{
		LogicalObject:        summary.LogicalObject,
		ActiveRepresentation: summary.ActiveRepresentation,
		Representations:      reps,
	}, nil
}

// HeadObject retrieves logical object and active representation metadata without reading the payload stream.
func (g *Gateway) HeadObject(ctx context.Context, objectID string) (manifest.ObjectSummary, error) {
	return g.catalog.GetObjectWithActive(ctx, objectID)
}

// ReadIdentityRange reads [offset, offset+length) strictly when the active representation is identity/none.
// Transformed representations explicitly return ErrRangeUnsupportedOnTransformed.
func (g *Gateway) ReadIdentityRange(ctx context.Context, objectID string, offset, length int64) (manifest.ObjectSummary, []byte, error) {
	summary, err := g.catalog.GetObjectWithActive(ctx, objectID)
	if err != nil {
		return manifest.ObjectSummary{}, nil, err
	}
	rep := summary.ActiveRepresentation
	if rep == nil {
		return manifest.ObjectSummary{}, nil, fmt.Errorf("object %s has no active representation", objectID)
	}
	if rep.Engine != "identity" || rep.Codec != "none" {
		return summary, nil, ErrRangeUnsupportedOnTransformed
	}
	data, err := g.store.GetRange(ctx, rep.PhysicalObjectKey, offset, length)
	if err != nil {
		return manifest.ObjectSummary{}, nil, err
	}
	return summary, data, nil
}

// DeleteObject cancels active jobs for objectID, deletes the catalog record atomically,
// and removes all associated physical/manifest objects from the ObjectStore (deferring any leased keys to pending_deletions).
func (g *Gateway) DeleteObject(ctx context.Context, objectID string) (int, error) {
	if jobs, err := g.catalog.ListJobsByObject(ctx, objectID); err == nil {
		for _, j := range jobs {
			if j.State == manifest.JobPending || j.State == manifest.JobRunning {
				_ = g.scheduler.Cancel(ctx, j.ID)
			}
		}
	}
	keys, err := g.catalog.DeleteObject(ctx, objectID)
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, k := range keys {
		if g.safeDeletePhysicalKey(ctx, k, "", objectID) {
			removed++
		}
	}
	return removed, nil
}

// CollectGarbage executes lease-aware garbage collection for deferred physical deletions.
func (g *Gateway) CollectGarbage(ctx context.Context) ([]string, error) {
	return g.recovery.CollectGarbage(ctx)
}

// RunMaintenanceSweep retires eligible superseded representations past gracePeriod and collects expired physical keys.
func (g *Gateway) RunMaintenanceSweep(ctx context.Context, gracePeriod time.Duration, keepIdentity bool) (int, []string, error) {
	objects, err := g.catalog.ListObjects(ctx)
	if err != nil {
		return 0, nil, err
	}
	retiredCount := 0
	for _, item := range objects {
		if n, rerr := g.recovery.RetireSuperseded(ctx, item.LogicalObject.ID, keepIdentity, gracePeriod); rerr == nil {
			retiredCount += n
		}
	}
	deleted, err := g.recovery.CollectGarbage(ctx)
	return retiredCount, deleted, err
}

// GCStats returns pending deletion and active read-lease counts for system monitoring.
func (g *Gateway) GCStats(ctx context.Context) (catalog.SystemGCStats, error) {
	return g.catalog.GCStats(ctx)
}

// Reconcile runs crash reconciliation across catalog, operation journal, and object store.
func (g *Gateway) Reconcile(ctx context.Context, opts recovery.ReconcileOptions) (recovery.ReconciliationReport, error) {
	return g.recovery.Reconcile(ctx, opts)
}

// ListJournal returns recent durable operation journal entries.
func (g *Gateway) ListJournal(ctx context.Context, limit int) ([]catalog.JournalEntry, error) {
	return g.catalog.ListJournal(ctx, limit)
}

func (g *Gateway) safeDeletePhysicalKey(ctx context.Context, key, repID, objectID string) bool {
	if hasRef, err := g.catalog.HasLiveRepresentationForPhysicalKey(ctx, key); err == nil && hasRef {
		return false
	}
	leased, err := g.catalog.HasActiveReadLeaseForKey(ctx, key)
	if err == nil && leased {
		_ = g.catalog.EnqueuePendingDeletion(ctx, key, repID, objectID, time.Now().UTC())
		return false
	}
	if err := g.store.Delete(ctx, key); err == nil || errors.Is(err, storage.ErrObjectNotFound) {
		return true
	}
	_ = g.catalog.EnqueuePendingDeletion(ctx, key, repID, objectID, time.Now().UTC())
	return false
}

type leaseReleasingReader struct {
	io.ReadCloser
	once    sync.Once
	onClose func()
}

func (l *leaseReleasingReader) Close() error {
	err := l.ReadCloser.Close()
	l.once.Do(l.onClose)
	return err
}

// ListObjects returns all stored logical objects with their active representations.
func (g *Gateway) ListObjects(ctx context.Context) ([]manifest.ObjectSummary, error) {
	return g.catalog.ListObjects(ctx)
}

// ListObjectsFiltered returns logical objects filtered by optional logical_key prefix and detected_format.
func (g *Gateway) ListObjectsFiltered(ctx context.Context, keyPrefix, format string) ([]manifest.ObjectSummary, error) {
	return g.catalog.ListObjectsFiltered(ctx, keyPrefix, format)
}

// BenchmarkMetrics returns real SQLite-measured storage and job optimization counters.
func (g *Gateway) BenchmarkMetrics(ctx context.Context) (catalog.BenchmarkMetrics, error) {
	return g.catalog.BenchmarkMetrics(ctx)
}

// HealthCheck verifies both catalog and object-store readiness.
func (g *Gateway) HealthCheck(ctx context.Context) error {
	if err := g.catalog.HealthCheck(ctx); err != nil {
		return err
	}
	return g.store.HealthCheck(ctx)
}

func findIdentityRepresentation(reps []manifest.Representation) *manifest.Representation {
	for i := range reps {
		if reps[i].Engine == "identity" && reps[i].Codec == "none" {
			return &reps[i]
		}
	}
	return nil
}

func sanitizeFilename(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == string(filepath.Separator) || base == "/" {
		return "unnamed.bin"
	}
	return base
}

// RegisterDictionary stores an immutable compression dictionary in ObjectStore, verifies its read-back
// SHA-256 via Shared Integrity Service, and commits provenance into SQLite + operation_journal.
func (g *Gateway) RegisterDictionary(ctx context.Context, format, version string, dictBytes []byte) (catalog.DictionaryRecord, error) {
	if len(dictBytes) == 0 {
		return catalog.DictionaryRecord{}, fmt.Errorf("dictionary payload cannot be empty")
	}
	id, err := integrity.NewUUID()
	if err != nil {
		return catalog.DictionaryRecord{}, err
	}
	if strings.TrimSpace(version) == "" {
		version = "1.0.0"
	}
	sum := sha256.Sum256(dictBytes)
	sumHex := hex.EncodeToString(sum[:])
	key := fmt.Sprintf("dictionaries/%s/%s.zdict", id, version)

	if _, err := g.store.PutStream(ctx, key, bytes.NewReader(dictBytes), int64(len(dictBytes)), "application/octet-stream"); err != nil {
		return catalog.DictionaryRecord{}, fmt.Errorf("store dictionary %s: %w", key, err)
	}
	if _, err := g.integrity.VerifyStoredObject(ctx, g.store, key, int64(len(dictBytes)), sumHex); err != nil {
		_ = g.store.Delete(context.Background(), key)
		return catalog.DictionaryRecord{}, fmt.Errorf("verify stored dictionary %s: %w", key, err)
	}

	rec := catalog.DictionaryRecord{
		ID:                id,
		Version:           version,
		Format:            strings.ToLower(strings.TrimSpace(format)),
		SHA256:            sumHex,
		SizeBytes:         int64(len(dictBytes)),
		StorageKey:        key,
		MinDecoderVersion: zstdcodec.CodecVersion,
		CreatedAt:         time.Now().UTC(),
	}
	if err := g.catalog.RegisterDictionary(ctx, rec); err != nil {
		_ = g.store.Delete(context.Background(), key)
		return catalog.DictionaryRecord{}, err
	}
	return rec, nil
}

func (g *Gateway) loadVerifiedDictionary(ctx context.Context, dep manifest.DictionaryDep) ([]byte, error) {
	rc, _, err := g.store.GetStream(ctx, dep.StorageKey)
	if err != nil {
		return nil, fmt.Errorf("fetch dictionary %q: %w", dep.StorageKey, err)
	}
	defer rc.Close()

	hasher := integrity.NewCountingHasher(io.LimitReader(rc, 16<<20))
	raw, err := io.ReadAll(hasher)
	if err != nil {
		return nil, fmt.Errorf("read dictionary %q: %w", dep.StorageKey, err)
	}
	if dep.SHA256 != "" && hasher.SumHex() != dep.SHA256 {
		return nil, fmt.Errorf("dictionary %s SHA-256 mismatch: got %s want %s", dep.ID, hasher.SumHex(), dep.SHA256)
	}
	return raw, nil
}
