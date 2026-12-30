package controller_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"io"
	"iris/internal/catalog"
	"iris/internal/controller"
	"iris/internal/detector"
	"iris/internal/dispatcher"
	"iris/internal/engines/contract"
	"iris/internal/manifest"
	"iris/internal/storage"
	"strings"
	"testing"
)

func TestSampleObjectBoundsAndControllerDecisions(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctrl := controller.New(store)

	// 1. Small file sampling must not read past EOF
	smallText := []byte(strings.Repeat("small text row,value\n", 10))
	if _, err := store.PutStream(ctx, "small.txt", bytes.NewReader(smallText), int64(len(smallText)), "text/plain"); err != nil {
		t.Fatal(err)
	}
	smallSample, err := controller.SampleObject(ctx, store, "small.txt", int64(len(smallText)))
	if err != nil {
		t.Fatalf("SampleObject small: %v", err)
	}
	if smallSample.SampledBytes != int64(len(smallText)) {
		t.Fatalf("small sample read %d bytes, want %d", smallSample.SampledBytes, len(smallText))
	}

	// 2. Large compressible file under low pressure -> adaptive level ("best" or "better")
	mediumLog := []byte(strings.Repeat("2026-12-14 12:00:00 INFO [worker] heartbeat ok\n", 4000))
	if _, err := store.PutStream(ctx, "medium.log", bytes.NewReader(mediumLog), int64(len(mediumLog)), "text/plain"); err != nil {
		t.Fatal(err)
	}
	decLow, err := ctrl.Decide(ctx, controller.DecisionInput{
		IdentityRep: manifest.Representation{
			OriginalSize:      int64(len(mediumLog)),
			PhysicalObjectKey: "medium.log",
		},
		Detection: detector.DetectionResult{Format: "log", Category: detector.CategoryText, TextEligible: true},
		Resources: controller.ResourceSnapshot{MemoryPressure: controller.PressureLow},
	})
	if err != nil {
		t.Fatalf("Decide low pressure: %v", err)
	}
	if decLow.Action != controller.ActionCompress || decLow.Level != "best" {
		t.Fatalf("expected compress level=best under low load, got action=%s level=%s (%s)", decLow.Action, decLow.Level, decLow.Reason)
	}

	// 3. Same file under high memory pressure -> adaptive downgrade to "fast"
	decHigh, err := ctrl.Decide(ctx, controller.DecisionInput{
		IdentityRep: manifest.Representation{
			OriginalSize:      int64(len(mediumLog)),
			PhysicalObjectKey: "medium.log",
		},
		Detection: detector.DetectionResult{Format: "log", Category: detector.CategoryText, TextEligible: true},
		Resources: controller.ResourceSnapshot{MemoryPressure: controller.PressureHigh},
	})
	if err != nil {
		t.Fatalf("Decide high pressure: %v", err)
	}
	if decHigh.Action != controller.ActionCompress || decHigh.Level != "fast" {
		t.Fatalf("expected compress level=fast under high pressure, got action=%s level=%s", decHigh.Action, decHigh.Level)
	}

	// 4. Random incompressible bytes -> sample estimator chooses passthrough
	randData := make([]byte, 64*1024)
	_, _ = rand.Read(randData)
	if _, err := store.PutStream(ctx, "rand.bin", bytes.NewReader(randData), int64(len(randData)), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	decRand, err := ctrl.Decide(ctx, controller.DecisionInput{
		IdentityRep: manifest.Representation{
			OriginalSize:      int64(len(randData)),
			PhysicalObjectKey: "rand.bin",
		},
		Detection: detector.DetectionResult{Format: "binary", Category: detector.CategoryBinary, TextEligible: false},
		Resources: controller.ResourceSnapshot{MemoryPressure: controller.PressureLow},
	})
	if err != nil {
		t.Fatalf("Decide random: %v", err)
	}
	if decRand.Action != controller.ActionPassthrough {
		t.Fatalf("expected passthrough for random data, got %s (%s)", decRand.Action, decRand.Reason)
	}

	// 5. Pre-compressed PDF -> immediate passthrough without sampling
	decPDF, err := ctrl.Decide(ctx, controller.DecisionInput{
		IdentityRep: manifest.Representation{OriginalSize: 500000, PhysicalObjectKey: "missing.pdf"},
		Detection:   detector.DetectionResult{Format: "pdf", Category: detector.CategoryDocument, PreCompressed: true},
		History:     catalog.FormatHistory{},
	})
	if err != nil {
		t.Fatalf("Decide pdf: %v", err)
	}
	if decPDF.Action != controller.ActionPassthrough {
		t.Fatalf("expected passthrough for pre-compressed PDF, got %s", decPDF.Action)
	}
}

func TestM11StructuredOutcomesAndCompleteSizeAccounting(t *testing.T) {
	// 1. EvaluateCandidateSize enforces full complete representation size (payload + sidecar/dict overhead)
	outExpand, _ := controller.EvaluateCandidateSize(1000, 900, 150, 0)
	if outExpand != controller.OutcomeExpansion {
		t.Fatalf("expected EXPANSION when payload+overhead > orig, got %s", outExpand)
	}
	outEqual, _ := controller.EvaluateCandidateSize(1000, 950, 50, 0)
	if outEqual != controller.OutcomeIdentityBetter {
		t.Fatalf("expected IDENTITY_BETTER when net savings == 0, got %s", outEqual)
	}
	outAccept, _ := controller.EvaluateCandidateSize(1000, 500, 100, 0)
	if outAccept != controller.OutcomeAcceptCandidate {
		t.Fatalf("expected ACCEPT_CANDIDATE when net savings > 0, got %s", outAccept)
	}

	// 2. Controller structured outcomes: ECONOMICALLY_UNATTRACTIVE (tiny file) & RESOURCE_LIMIT_EXCEEDED
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctrl := controller.New(store)
	ctx := context.Background()

	decSmall, err := ctrl.Decide(ctx, controller.DecisionInput{
		IdentityRep: manifest.Representation{OriginalSize: 16},
		Detection:   detector.DetectionResult{Format: "txt", Category: detector.CategoryText, TextEligible: true},
	})
	if err != nil || decSmall.Outcome != controller.OutcomeEconomicallyUnattractive {
		t.Fatalf("expected ECONOMICALLY_UNATTRACTIVE for tiny file, got %+v err=%v", decSmall, err)
	}

	decRes, err := ctrl.Decide(ctx, controller.DecisionInput{
		IdentityRep:    manifest.Representation{OriginalSize: 16 << 20},
		Detection:      detector.DetectionResult{Format: "log", Category: detector.CategoryText, TextEligible: true},
		PerJobMemLimit: 8 << 20,
		Resources: controller.ResourceSnapshot{
			GlobalMemoryBudgetBytes: 8 << 20,
			AvailableMemoryBytes:    1 << 20,
			MaxConcurrentJobs:       2,
			ActiveJobs:              2,
		},
	})
	if err != nil || decRes.Outcome != controller.OutcomeResourceLimitExceeded {
		t.Fatalf("expected RESOURCE_LIMIT_EXCEEDED under exhausted worker/memory budget, got %+v err=%v", decRes, err)
	}
}

type stubJBRDEngine struct{}

func (stubJBRDEngine) Name() string { return "image" }
func (stubJBRDEngine) Supports(det detector.DetectionResult) bool {
	return det.Format == "jpeg"
}
func (stubJBRDEngine) Candidates(_ context.Context, _ detector.DetectionResult, _ int64, _ string) ([]contract.CandidateSpec, error) {
	return []contract.CandidateSpec{
		{Engine: "image", Codec: "jxl-jbrd", Level: "lossless_jpeg=1", Priority: 85},
		{Engine: "image", Codec: "zstd", Level: "default", Priority: 40},
	}, nil
}
func (stubJBRDEngine) Compress(context.Context, contract.CandidateSpec, io.Reader, io.Writer, contract.ResourceBudget) (contract.StageOutput, error) {
	return contract.StageOutput{}, nil
}
func (stubJBRDEngine) Decompress(context.Context, string, io.Reader, io.Writer, contract.DecodeLimits) error {
	return nil
}

func TestControllerSpecializedJBRDBypassesZstdSampleThreshold(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	incompressibleJPG := make([]byte, 32*1024)
	_, _ = rand.Read(incompressibleJPG)
	copy(incompressibleJPG[:4], []byte{0xFF, 0xD8, 0xFF, 0xE0})
	if _, err := store.PutStream(ctx, "photo.jpg", bytes.NewReader(incompressibleJPG), int64(len(incompressibleJPG)), "image/jpeg"); err != nil {
		t.Fatal(err)
	}

	disp := dispatcher.New(nil, stubJBRDEngine{}, nil, nil)
	ctrl := controller.NewWithDispatcher(store, disp)
	dec, err := ctrl.Decide(ctx, controller.DecisionInput{
		IdentityRep: manifest.Representation{OriginalSize: int64(len(incompressibleJPG)), PhysicalObjectKey: "photo.jpg"},
		Detection:   detector.DetectionResult{Outcome: detector.OutcomeSupportedCandidate, Format: "jpeg", Category: detector.CategoryImage, PreCompressed: true},
	})
	if err != nil {
		t.Fatalf("Decide jpeg: %v", err)
	}
	if dec.Action != controller.ActionCompress || len(dec.CandidatePlan) != 1 || dec.CandidatePlan[0].Codec != "jxl-jbrd" {
		t.Fatalf("expected controller to schedule only jxl-jbrd despite low zstd sample, got %+v", dec)
	}
}

func TestControllerModeratelyCompressiblePNGExceedsImageThreshold(t *testing.T) {
	ctx := context.Background()
	store, err := storage.NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Construct PNG-shaped bytes where ~10% compresses under Zstd (between 3% image floor and 15% generic binary floor).
	noise := make([]byte, 20*1024)
	_, _ = rand.Read(noise)
	pngLike := append([]byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 13, 'I', 'H', 'D', 'R'}, noise...)
	pngLike = append(pngLike, bytes.Repeat([]byte{0x41}, 2500)...)
	if _, err := store.PutStream(ctx, "gemini.png", bytes.NewReader(pngLike), int64(len(pngLike)), "image/png"); err != nil {
		t.Fatal(err)
	}
	ctrl := controller.New(store)
	dec, err := ctrl.Decide(ctx, controller.DecisionInput{
		IdentityRep:    manifest.Representation{OriginalSize: int64(len(pngLike)), PhysicalObjectKey: "gemini.png"},
		Detection:      detector.DetectionResult{Outcome: detector.OutcomeSupportedCandidate, Format: "png", Category: detector.CategoryImage, PreCompressed: true},
		RequestedLevel: "auto",
	})
	if err != nil {
		t.Fatalf("Decide png: %v", err)
	}
	if dec.Action != controller.ActionCompress {
		t.Fatalf("expected compress for moderately compressible PNG (>3%% sample), got %s (%s)", dec.Action, dec.Reason)
	}
}

