package controller

import (
	"context"
	"fmt"
	"iris/internal/catalog"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/detector"
	"iris/internal/dispatcher"
	"iris/internal/engines/contract"
	"iris/internal/manifest"
	"iris/internal/storage"
	"strings"
)

const (
	minCompressibleSizeBytes int64   = 64
	minTextSampleSavingsPct  float64 = 2.0
	minDocSampleSavingsPct   float64 = 2.0
	minImageSampleSavingsPct float64 = 3.0
	minBinSampleSavingsPct   float64 = 15.0
)

// DecisionAction indicates whether an object should be compressed or retained as identity.
type DecisionAction string

const (
	ActionCompress    DecisionAction = "compress"
	ActionPassthrough DecisionAction = "passthrough"
)

// Decision records the Optimization Controller's policy output and rationale.
type Decision struct {
	Action              DecisionAction           `json:"action"`
	Outcome             OutcomeCode              `json:"outcome,omitempty"`
	Engine              string                   `json:"engine"`
	Algorithm           string                   `json:"algorithm"`
	Level               string                   `json:"level,omitempty"`
	Priority            int                      `json:"priority"`
	MaxTrials           int                      `json:"max_trials"`
	CandidatePlan       []contract.CandidateSpec `json:"candidate_plan,omitempty"`
	MemoryBudgetBytes   int64                    `json:"memory_budget_bytes"`
	CPUTimeoutSeconds   int                      `json:"cpu_timeout_seconds"`
	EstimatedSavingsPct float64                  `json:"estimated_savings_pct"`
	EstimatedSavedBytes int64                    `json:"estimated_saved_bytes"`
	Sample              *SampleResult            `json:"sample,omitempty"`
	Reason              string                   `json:"reason"`
}

// DecisionInput bundles all inputs evaluated by the Optimization Controller.
type DecisionInput struct {
	Object         manifest.LogicalObject
	IdentityRep    manifest.Representation
	Detection      detector.DetectionResult
	History        catalog.FormatHistory
	Resources      ResourceSnapshot
	RequestedLevel string
	PerJobMemLimit int64
	PerJobTimeout  int
}

// Controller implements sample-based compressibility estimation, adaptive level selection,
// and resource-aware policy decisions.
type Controller struct {
	store      storage.ObjectStore
	dispatcher *dispatcher.Dispatcher
}

// New creates a new Optimization Controller without an explicit Dispatcher (for standalone policy tests).
func New(store storage.ObjectStore) *Controller {
	return &Controller{store: store}
}

// NewWithDispatcher creates an Optimization Controller bound to the Dispatcher so policy evaluation
// consults authoritative engine routing and engine-provided candidate specs.
func NewWithDispatcher(store storage.ObjectStore, disp *dispatcher.Dispatcher) *Controller {
	return &Controller{
		store:      store,
		dispatcher: disp,
	}
}

// Decide evaluates format metadata, bounded samples, historical ratios, and system resources
// to decide whether and how to optimize an object.
func (c *Controller) Decide(ctx context.Context, in DecisionInput) (Decision, error) {
	perJobMem := in.PerJobMemLimit
	if perJobMem <= 0 {
		perJobMem = 64 << 20
	}
	perJobTimeout := in.PerJobTimeout
	if perJobTimeout <= 0 {
		perJobTimeout = 120
	}

	origSize := in.IdentityRep.OriginalSize
	reqLevel := strings.ToLower(strings.TrimSpace(in.RequestedLevel))

	baseDecision := Decision{
		Action:            ActionPassthrough,
		Outcome:           OutcomeIdentityBetter,
		Engine:            "identity",
		Algorithm:         "none",
		Priority:          20,
		MaxTrials:         1,
		MemoryBudgetBytes: EstimateJobMemory(origSize, perJobMem),
		CPUTimeoutSeconds: perJobTimeout,
	}

	if reqLevel == "none" {
		baseDecision.Reason = "optimization explicitly disabled (level=none)"
		return baseDecision, nil
	}

	if origSize < minCompressibleSizeBytes {
		baseDecision.Outcome = OutcomeEconomicallyUnattractive
		baseDecision.Reason = fmt.Sprintf("file size (%d bytes) below minimum threshold (%d bytes)", origSize, minCompressibleSizeBytes)
		return baseDecision, nil
	}

	if in.Resources.GlobalMemoryBudgetBytes > 0 && in.Resources.MaxConcurrentJobs > 0 &&
		in.Resources.ActiveJobs >= in.Resources.MaxConcurrentJobs &&
		in.Resources.AvailableMemoryBytes < baseDecision.MemoryBudgetBytes {
		baseDecision.Outcome = OutcomeResourceLimitExceeded
		baseDecision.Reason = fmt.Sprintf("resource budget exceeded (avail=%d < reserve=%d, active=%d/%d)",
			in.Resources.AvailableMemoryBytes, baseDecision.MemoryBudgetBytes, in.Resources.ActiveJobs, in.Resources.MaxConcurrentJobs)
		return baseDecision, nil
	}

	// Validate explicit level early if provided.
	if reqLevel != "" && reqLevel != "auto" {
		if _, _, err := zstdcodec.ResolveLevel(reqLevel); err != nil {
			return Decision{}, err
		}
	}

	isText := in.Detection.TextEligible
	threshold := minBinSampleSavingsPct
	engineName := "generic"
	algoName := zstdcodec.CodecName
	if isText {
		threshold = minTextSampleSavingsPct
		engineName = "text"
	} else if in.Detection.Category == detector.CategoryImage {
		threshold = minImageSampleSavingsPct
		engineName = "image"
	} else if in.Detection.Category == detector.CategoryDocument && in.Detection.Format == "pdf" {
		threshold = minDocSampleSavingsPct
	}

	var plan []contract.CandidateSpec
	if c.dispatcher != nil {
		route := c.dispatcher.Route(in.Detection)
		if route.Engine == nil {
			switch in.Detection.Outcome {
			case detector.OutcomeMalformed:
				baseDecision.Outcome = OutcomeUnsafe
			default:
				baseDecision.Outcome = OutcomeUnsupported
			}
			baseDecision.Reason = route.Reason
			return baseDecision, nil
		}
		candidates, err := route.Engine.Candidates(ctx, in.Detection, origSize, reqLevel)
		if err != nil {
			return Decision{}, fmt.Errorf("query engine %q candidates: %w", route.Engine.Name(), err)
		}
		if len(candidates) == 0 {
			baseDecision.Outcome = OutcomeUnsupported
			baseDecision.Reason = fmt.Sprintf("engine %q offered no eligible candidates for %q (pre_compressed=%v); retaining identity",
				route.Engine.Name(), in.Detection.Format, in.Detection.PreCompressed)
			return baseDecision, nil
		}
		plan = candidates
		engineName = candidates[0].Engine
		algoName = candidates[0].Codec
	} else {
		if in.Detection.PreCompressed && reqLevel == "" {
			baseDecision.Outcome = OutcomeUnsupported
			baseDecision.Reason = fmt.Sprintf("format %q is already pre-compressed; retaining identity", in.Detection.Format)
			return baseDecision, nil
		}
		if in.Detection.Outcome == detector.OutcomeMalformed || in.Detection.Outcome == detector.OutcomeAmbiguous {
			baseDecision.Outcome = OutcomeUnsafe
			baseDecision.Reason = in.Detection.OutcomeReason
			return baseDecision, nil
		}
		if in.Detection.Outcome == detector.OutcomeUnsupported {
			baseDecision.Outcome = OutcomeUnsupported
			baseDecision.Reason = in.Detection.OutcomeReason
			return baseDecision, nil
		}
	}

	// Run bounded sample-based compressibility probe.
	sample, err := SampleObject(ctx, c.store, in.IdentityRep.PhysicalObjectKey, origSize)
	if err != nil {
		return Decision{}, fmt.Errorf("sample compressibility probe: %w", err)
	}
	baseDecision.Sample = &sample
	baseDecision.EstimatedSavingsPct = sample.EstimatedSavingsPct

	if sample.EstimatedSavingsPct < threshold {
		specialized := filterSpecializedCandidates(plan)
		if len(specialized) == 0 {
			baseDecision.Outcome = OutcomeIdentityBetter
			baseDecision.Reason = fmt.Sprintf(
				"sample compressibility %.1f%% below %.1f%% threshold for %s (%s); retaining identity",
				sample.EstimatedSavingsPct, threshold, in.Detection.Format, engineName,
			)
			return baseDecision, nil
		}
		plan = specialized
		engineName = plan[0].Engine
		algoName = plan[0].Codec
	}

	// Select compression level adaptively (or honor explicit override).
	chosenLevel := reqLevel
	levelRationale := "explicitly requested"
	if chosenLevel == "" || chosenLevel == "auto" {
		chosenLevel, levelRationale = chooseAdaptiveLevel(origSize, sample, in.History, in.Resources, isText)
	}

	maxTrials := boundedTrialLimit(in.Resources, len(plan))
	if len(plan) > 0 {
		trimmed := make([]contract.CandidateSpec, 0, maxTrials)
		for i := 0; i < len(plan) && i < maxTrials; i++ {
			sp := plan[i]
			if sp.Codec == zstdcodec.CodecName && (reqLevel == "" || reqLevel == "auto") {
				sp.Level = chosenLevel
			}
			trimmed = append(trimmed, sp)
		}
		plan = trimmed
	}

	estSaved := int64(float64(origSize) * (sample.EstimatedSavingsPct / 100.0))
	if estSaved < 0 {
		estSaved = 0
	}

	priority := computePriority(origSize, estSaved, isText, in.Resources)

	return Decision{
		Action:              ActionCompress,
		Outcome:             OutcomeAcceptCandidate,
		Engine:              engineName,
		Algorithm:           algoName,
		Level:               chosenLevel,
		Priority:            priority,
		MaxTrials:           maxTrials,
		CandidatePlan:       plan,
		MemoryBudgetBytes:   EstimateJobMemory(origSize, perJobMem),
		CPUTimeoutSeconds:   perJobTimeout,
		EstimatedSavingsPct: sample.EstimatedSavingsPct,
		EstimatedSavedBytes: estSaved,
		Sample:              &sample,
		Reason: fmt.Sprintf(
			"sample savings %.1f%% (%s); selected %s/%s level=%s (trials=%d, %s)",
			sample.EstimatedSavingsPct, in.Detection.Format, engineName, algoName, chosenLevel, maxTrials, levelRationale,
		),
	}, nil
}

// EstimateJobMemory bounds per-job memory reservation based on file size and configured limit.
func EstimateJobMemory(origSize, maxPerJob int64) int64 {
	if maxPerJob <= 0 {
		maxPerJob = 64 << 20
	}
	// Streaming Zstd uses bounded buffers; reserve proportional to size up to maxPerJob, minimum 4 MiB.
	const minReserve int64 = 4 << 20
	est := origSize / 4
	if est < minReserve {
		est = minReserve
	}
	if est > maxPerJob {
		est = maxPerJob
	}
	return est
}

func chooseAdaptiveLevel(
	origSize int64,
	sample SampleResult,
	hist catalog.FormatHistory,
	res ResourceSnapshot,
	isText bool,
) (string, string) {
	// Under high resource pressure or deep queue, prefer fast Zstd to reduce CPU & memory load.
	if res.MemoryPressure == PressureHigh || res.PendingJobs > 10 {
		return "fast", "high resource pressure / queue backlog"
	}

	// Very large files (>= 16 MiB) default to fast/default to keep throughput predictable.
	if origSize >= 16<<20 {
		if res.MemoryPressure == PressureModerate {
			return "fast", "large file under moderate load"
		}
		return "default", "large file balanced throughput"
	}

	// Non-text compressible binaries/images/documents scale up from default to better when low load allows.
	if !isText {
		if sample.EstimatedSavingsPct >= 20.0 && origSize <= 16<<20 && res.MemoryPressure == PressureLow {
			return "better", "compressible non-text payload under low load"
		}
		if sample.EstimatedSavingsPct >= 5.0 && res.MemoryPressure == PressureLow {
			return "default", "moderately compressible non-text payload"
		}
		return "fast", "binary fast-pass policy"
	}

	// Small/medium highly compressible text under low load benefits from stronger Zstd levels.
	if origSize <= 1<<20 && sample.EstimatedSavingsPct >= 45.0 && res.MemoryPressure == PressureLow {
		return "best", "high-compressibility small/medium text under low load"
	}
	if origSize <= 8<<20 && (sample.EstimatedSavingsPct >= 25.0 || (hist.SampleCount >= 3 && hist.AvgSavingsRatio >= 0.35)) && res.MemoryPressure == PressureLow {
		return "better", "compressible text with low system load"
	}

	return "default", "balanced default policy"
}

func computePriority(origSize, estSaved int64, isText bool, res ResourceSnapshot) int {
	priority := 40
	if isText {
		priority += 15
	}
	// Boost objects expected to save substantial storage bytes, capped cleanly.
	kbSaved := int(estSaved / 1024)
	if kbSaved > 35 {
		kbSaved = 35
	}
	priority += kbSaved

	// Slightly prioritize smaller quick wins when queue is backed up.
	if res.PendingJobs > 5 && origSize <= 1<<20 {
		priority += 10
	}
	if priority > 100 {
		priority = 100
	}
	if priority < 1 {
		priority = 1
	}
	return priority
}

// filterSpecializedCandidates keeps format-native structural transforms (JPEG XL JBRD or PDF stream partitioning)
// whose compressibility does not depend solely on generic Zstd raw-byte sampling.
func filterSpecializedCandidates(plan []contract.CandidateSpec) []contract.CandidateSpec {
	var out []contract.CandidateSpec
	for _, sp := range plan {
		if sp.Codec == "jxl-jbrd" || sp.Codec == "pdf-partition" || sp.Codec == "zip-partition" {
			out = append(out, sp)
		}
	}
	return out
}

