package generic_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"iris/internal/compression/generic"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/detector"
	"iris/internal/engines/contract"
	imgengine "iris/internal/engines/image"
	"testing"
)

func TestGenericCapabilityIsolationAndRoundTrip(t *testing.T) {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	cap := generic.New(codecs)

	if cap.Name() != "generic" {
		t.Fatalf("expected generic capability name, got %s", cap.Name())
	}

	// Generic capability MUST NOT hijack Text, Image, or Video formats
	for _, cat := range []detector.Category{detector.CategoryText, detector.CategoryImage, detector.CategoryVideo} {
		if cap.Supports(detector.DetectionResult{Outcome: detector.OutcomeSupportedCandidate, Category: cat}) {
			t.Fatalf("generic capability must not claim ownership of %s category", cat)
		}
	}

	sqliteDet := detector.DetectionResult{
		Outcome:  detector.OutcomeSupportedCandidate,
		Format:   "sqlite3",
		Category: detector.CategoryBinary,
	}
	if !cap.Supports(sqliteDet) {
		t.Fatal("expected generic capability to support sqlite3 binary")
	}

	orig := bytes.Repeat([]byte("SQLite format 3\x00TABLE_PAGE_ZERO_PAD"), 800)
	origSHA := sha256.Sum256(orig)

	ctx := context.Background()
	cands, err := cap.Candidates(ctx, sqliteDet, int64(len(orig)), "")
	if err != nil || len(cands) == 0 {
		t.Fatalf("expected candidates, err=%v len=%d", err, len(cands))
	}

	var compressed bytes.Buffer
	stageOut, err := cap.Compress(ctx, cands[0], bytes.NewReader(orig), &compressed, contract.ResourceBudget{})
	if err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if stageOut.Engine != "generic" || compressed.Len() >= len(orig) {
		t.Fatalf("unexpected generic compress result: %+v len=%d", stageOut, compressed.Len())
	}

	var restored bytes.Buffer
	if err := cap.Decompress(ctx, stageOut.Codec, bytes.NewReader(compressed.Bytes()), &restored, contract.DecodeLimits{
		MaxDecompressedBytes: int64(len(orig)),
	}); err != nil {
		t.Fatalf("Decompress: %v", err)
	}
	if sha256.Sum256(restored.Bytes()) != origSHA {
		t.Fatal("SHA-256 mismatch on restored generic binary")
	}
}

func TestPDFPartitionValidationAndBombDefenses(t *testing.T) {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	ctx := context.Background()

	// Truncated / malformed IRISPDF1 headers and oversized DecodeLimits must fail safely.
	var out bytes.Buffer
	if err := generic.DecompressPDFPartition(ctx, codecs, imgengine.ProbeJBRDBinaries(), bytes.NewReader([]byte("BADMAGIC")), &out, contract.DecodeLimits{}); err == nil {
		t.Fatal("expected error for bad pdf-partition header")
	}

	// Valid IRISPDF1 header declaring 1 MiB original with MaxDecompressedBytes=100 must be rejected cleanly.
	var bombFrame bytes.Buffer
	bombFrame.WriteString("IRISPDF1")
	bombFrame.Write([]byte{0, 0, 0, 0, 0, 0x10, 0, 0}) // 1 MiB declared origSize
	bombFrame.Write([]byte{0, 0, 0, 1})                // 1 region
	if err := generic.DecompressPDFPartition(ctx, codecs, imgengine.ProbeJBRDBinaries(), &bombFrame, &out, contract.DecodeLimits{MaxDecompressedBytes: 100}); err == nil {
		t.Fatal("expected DecodeLimits ceiling rejection on oversized pdf-partition frame")
	}
}

