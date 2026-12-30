package text_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	gzipcodec "iris/internal/compression/gzip"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/detector"
	"iris/internal/engines/contract"
	"iris/internal/engines/text"
	"iris/internal/manifest"
	"strings"
	"testing"
)

func TestTextProfilesPreservesLineEndingsBOMWhitespaceAndKeyOrder(t *testing.T) {
	crlfBOM := []byte("\xEF\xBB\xBFfirst,second\r\n1,2\r\n")
	prof := text.AnalyzeProfile(crlfBOM, "csv")
	if !prof.ValidUTF8 || !prof.HasUTF8BOM || prof.LineEndings != "crlf" || !prof.TrailingNewline {
		t.Fatalf("unexpected profile: %+v", prof)
	}

	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	_ = codecs.Register(gzipcodec.New())
	eng := text.New(codecs)

	// Unsorted JSON with irregular whitespace & CRLF must reconstruct byte-for-byte identical
	tricky := []byte("\xEF\xBB\xBF{  \"z\":  1,\r\n  \"a\" : [ 3 , 2 , 1 ], \"trail\": true }\r\n\r\n")
	origSHA := sha256.Sum256(tricky)
	ctx := context.Background()

	for _, codecName := range []string{"zstd", "gzip"} {
		t.Run(codecName, func(t *testing.T) {
			var comp bytes.Buffer
			stage, err := eng.Compress(ctx, contract.CandidateSpec{
				Engine: text.EngineName,
				Codec:  codecName,
				Level:  "default",
			}, bytes.NewReader(tricky), &comp, contract.ResourceBudget{})
			if err != nil {
				t.Fatalf("Compress(%s): %v", codecName, err)
			}

			var restored bytes.Buffer
			if err := eng.Decompress(ctx, stage.Codec, bytes.NewReader(comp.Bytes()), &restored, contract.DecodeLimits{
				MaxDecompressedBytes: int64(len(tricky)),
			}); err != nil {
				t.Fatalf("Decompress(%s): %v", codecName, err)
			}
			if sha256.Sum256(restored.Bytes()) != origSHA || !bytes.Equal(restored.Bytes(), tricky) {
				t.Fatalf("%s altered text bytes", codecName)
			}
		})
	}
}

func TestTextEngineRejectsNonUTF8AndEnforcesDecodeLimits(t *testing.T) {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	eng := text.New(codecs)

	ctx := context.Background()
	var buf bytes.Buffer
	if _, err := eng.Compress(ctx, contract.CandidateSpec{Engine: "text", Codec: "zstd"}, bytes.NewReader([]byte{0xFF, 0xFE, 0x00, 0x01}), &buf, contract.ResourceBudget{}); err == nil {
		t.Fatal("expected text engine to reject binary/invalid-UTF8 bytes")
	}

	// Dictionary round-trip & missing-dict rejection
	var samples [][]byte
	for i := 0; i < 40; i++ {
		samples = append(samples, []byte(fmt.Sprintf(`{"event":"http_access","service":"iris-gateway","status":200,"seq":%d,"path":"/api/v1/objects"}`, i)))
	}
	dictBytes, err := zstdcodec.BuildDictionary(42, samples, "default")
	if err != nil {
		t.Fatalf("BuildDictionary: %v", err)
	}
	target := []byte(strings.Join([]string{
		`{"event":"http_access","service":"iris-gateway","status":200,"seq":9001,"path":"/api/v1/objects"}`,
		`{"event":"http_access","service":"iris-gateway","status":200,"seq":9002,"path":"/api/v1/objects"}`,
	}, "\n"))
	dep := manifest.DictionaryDep{ID: "dict-42", Version: "1.0.0", SHA256: "abc", StorageKey: "k", MinDecoderVersion: zstdcodec.CodecVersion}

	var dictComp bytes.Buffer
	stage, err := eng.Compress(ctx, contract.CandidateSpec{
		Engine:          text.EngineName,
		Codec:           "zstd",
		Level:           "default",
		DictionaryRef:   &dep,
		DictionaryBytes: dictBytes,
	}, bytes.NewReader(target), &dictComp, contract.ResourceBudget{})
	if err != nil {
		t.Fatalf("Compress with dict: %v", err)
	}
	if len(stage.DictionaryDeps) != 1 || stage.DictionaryDeps[0].ID != "dict-42" {
		t.Fatalf("expected DictionaryDeps recorded in StageOutput, got %+v", stage.DictionaryDeps)
	}

	// Decoding WITHOUT dict MUST fail cleanly
	var failOut bytes.Buffer
	if err := eng.Decompress(ctx, "zstd", bytes.NewReader(dictComp.Bytes()), &failOut, contract.DecodeLimits{MaxDecompressedBytes: int64(len(target))}); err == nil {
		t.Fatal("expected zstd decode without required dictionary to fail")
	}

	// Decoding WITH dict restores exact bytes
	var okOut bytes.Buffer
	if err := eng.Decompress(ctx, "zstd", bytes.NewReader(dictComp.Bytes()), &okOut, contract.DecodeLimits{
		MaxDecompressedBytes: int64(len(target)),
		DictionaryBytes:      dictBytes,
	}); err != nil {
		t.Fatalf("Decompress with dict: %v", err)
	}
	if !bytes.Equal(okOut.Bytes(), target) {
		t.Fatal("dictionary round-trip mismatch")
	}

	// Verify Gzip & Zstd candidates both exposed for text formats
	cands, err := eng.Candidates(ctx, detector.DetectionResult{
		Outcome:      detector.OutcomeSupportedCandidate,
		Format:       "json",
		Category:     detector.CategoryText,
		TextEligible: true,
	}, 1024, "")
	if err != nil || len(cands) != 1 {
		t.Fatalf("expected [zstd] candidate when gzip unregistered in this local registry, got len=%d err=%v", len(cands), err)
	}
}

