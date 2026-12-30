package image_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	stdimg "image"
	"image/color"
	stdjpeg "image/jpeg"
	stdpng "image/png"
	gzipcodec "iris/internal/compression/gzip"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/detector"
	"iris/internal/engines/contract"
	imgengine "iris/internal/engines/image"
	"testing"
)

func buildSyntheticJPEGSegment(marker byte, payload []byte) []byte {
	var seg bytes.Buffer
	seg.Write([]byte{0xFF, marker})
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(payload)+2))
	seg.Write(lenBuf[:])
	seg.Write(payload)
	return seg.Bytes()
}

func realMinimalJPEG(t *testing.T) []byte {
	t.Helper()
	im := stdimg.NewRGBA(stdimg.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			im.SetRGBA(x, y, color.RGBA{R: uint8(x * 16), G: uint8(y * 16), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := stdjpeg.Encode(&buf, im, &stdjpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func injectJPEGSegmentsAfterSOI(origJPEG []byte, extraSegments ...[]byte) []byte {
	var out bytes.Buffer
	out.Write(origJPEG[:2]) // FF D8
	for _, seg := range extraSegments {
		out.Write(seg)
	}
	out.Write(origJPEG[2:])
	return out.Bytes()
}

func TestImageEngineRoundTripAndSafety(t *testing.T) {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	_ = codecs.Register(gzipcodec.New())
	eng := imgengine.New(codecs)

	if eng.Name() != "image" {
		t.Fatalf("expected name image, got %s", eng.Name())
	}

	// Valid uncompressed TIFF byte stream preserving exact bytes
	tiffHeader := []byte{'I', 'I', '*', 0x00, 0x08, 0x00, 0x00, 0x00}
	orig := append(tiffHeader, bytes.Repeat([]byte{0x42, 0x42, 0x42, 0x00, 0x10, 0x20, 0x30, 0x40}, 2000)...)
	origSHA := sha256.Sum256(orig)

	det := detector.DetectionResult{
		Outcome:  detector.OutcomeSupportedCandidate,
		Format:   "tiff",
		Category: detector.CategoryImage,
	}
	if !eng.Supports(det) {
		t.Fatal("expected image engine to support TIFF")
	}

	ctx := context.Background()
	cands, err := eng.Candidates(ctx, det, int64(len(orig)), "")
	if err != nil || len(cands) < 2 {
		t.Fatalf("expected zstd + gzip TIFF candidates, err=%v len=%d", err, len(cands))
	}

	var compressed bytes.Buffer
	stageOut, err := eng.Compress(ctx, cands[0], bytes.NewReader(orig), &compressed, contract.ResourceBudget{})
	if err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if stageOut.Engine != "image" || stageOut.Codec != "zstd" {
		t.Fatalf("unexpected StageOutput: %+v", stageOut)
	}
	if compressed.Len() >= len(orig) {
		t.Fatalf("expected TIFF compression reduction: orig=%d comp=%d", len(orig), compressed.Len())
	}

	var restored bytes.Buffer
	err = eng.Decompress(ctx, stageOut.Codec, bytes.NewReader(compressed.Bytes()), &restored, contract.DecodeLimits{
		MaxDecompressedBytes: int64(len(orig)),
	})
	if err != nil {
		t.Fatalf("Decompress: %v", err)
	}
	if sha256.Sum256(restored.Bytes()) != origSHA || !bytes.Equal(restored.Bytes(), orig) {
		t.Fatal("exact-byte SHA-256 mismatch on restored TIFF")
	}

	// Malformed non-image header and corrupt WebP/TIFF headers must be rejected
	for _, badBytes := range [][]byte{
		[]byte("NOT_AN_IMAGE"),
		{'I', 'I', '*', 0x00, 0x02, 0x00, 0x00, 0x00}, // TIFF IFD offset < 8
		[]byte("RIFF\x20\x00\x00\x00WEBPBAD!1234"),     // WebP invalid chunk
	} {
		var bad bytes.Buffer
		if _, err := eng.Compress(ctx, cands[0], bytes.NewReader(badBytes), &bad, contract.ResourceBudget{}); err == nil {
			t.Fatalf("expected image engine to reject malformed header %x", badBytes)
		}
	}

	// DecodeLimits ceiling violation must fail cleanly
	var bombOut bytes.Buffer
	if err := eng.Decompress(ctx, stageOut.Codec, bytes.NewReader(compressed.Bytes()), &bombOut, contract.DecodeLimits{
		MaxDecompressedBytes: 32,
	}); err == nil {
		t.Fatal("expected DecodeLimits ceiling violation error")
	}
}

func TestJPEGVariantsPNGAndJBRDHonestProbe(t *testing.T) {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	eng := imgengine.New(codecs)

	// 1. Baseline JPEG with injected EXIF + ICC + trailing padding -> byte-exact preservation
	baseJPG := realMinimalJPEG(t)
	exifSeg := buildSyntheticJPEGSegment(0xE1, append([]byte("Exif\x00\x00"), bytes.Repeat([]byte("CAMERA-MODEL-EXIF"), 20)...))
	iccSeg := buildSyntheticJPEGSegment(0xE2, append([]byte("ICC_PROFILE\x00"), bytes.Repeat([]byte{0x12, 0x34}, 20)...))
	richJPG := append(injectJPEGSegmentsAfterSOI(baseJPG, exifSeg, iccSeg), []byte("TRAILING-PAD-BYTES")...)

	info := imgengine.InspectJPEG(richJPG, true)
	if !info.Valid || info.Mode != "baseline" || !info.HasEXIF || !info.HasICC || !info.HasEOI || !info.JBRDEligible {
		t.Fatalf("unexpected baseline EXIF/ICC JPEG inspection: %+v", info)
	}

	// Compress and restore richJPG cleanly via Zstd wrapper -> trailing pad + EXIF + ICC preserved byte-exact
	ctx := context.Background()
	var compJPG, decJPG bytes.Buffer
	stage, err := eng.Compress(ctx, contract.CandidateSpec{Engine: imgengine.EngineName, Codec: "zstd", Level: "best"}, bytes.NewReader(richJPG), &compJPG, contract.ResourceBudget{})
	if err != nil {
		t.Fatalf("Compress richJPG: %v", err)
	}
	if err := eng.Decompress(ctx, stage.Codec, bytes.NewReader(compJPG.Bytes()), &decJPG, contract.DecodeLimits{MaxDecompressedBytes: int64(len(richJPG))}); err != nil {
		t.Fatalf("Decompress richJPG: %v", err)
	}
	if !bytes.Equal(decJPG.Bytes(), richJPG) {
		t.Fatal("JPEG EXIF/ICC/trailing padding exact-byte mismatch")
	}

	// 2. Progressive (SOF2) variant
	progJPG := bytes.Join([][]byte{
		{0xFF, 0xD8},
		buildSyntheticJPEGSegment(0xC2, []byte{8, 0, 16, 0, 16, 3, 1, 0x11, 0, 2, 0x11, 1, 3, 0x11, 1}),
		buildSyntheticJPEGSegment(0xDA, []byte{3, 1, 0, 2, 0, 3, 0, 0, 63, 0}),
		{0x00, 0xFF, 0xD9},
	}, nil)
	progInfo := imgengine.InspectJPEG(progJPG, true)
	if !progInfo.Valid || progInfo.Mode != "progressive" || !progInfo.JBRDEligible {
		t.Fatalf("unexpected progressive JPEG inspection: %+v", progInfo)
	}

	// 3. 4-component CMYK SOF0 variant -> flagged IsCMYKOrYCCK, NOT JBRDEligible
	cmykJPG := bytes.Join([][]byte{
		{0xFF, 0xD8},
		buildSyntheticJPEGSegment(0xC0, []byte{8, 0, 16, 0, 16, 4, 1, 0x11, 0, 2, 0x11, 1, 3, 0x11, 1, 4, 0x11, 1}),
		buildSyntheticJPEGSegment(0xDA, []byte{1, 1, 0, 0, 63, 0}),
		{0x00, 0xFF, 0xD9},
	}, nil)
	cmykInfo := imgengine.InspectJPEG(cmykJPG, true)
	if !cmykInfo.Valid || !cmykInfo.IsCMYKOrYCCK || cmykInfo.JBRDEligible {
		t.Fatalf("expected CMYK 4-component JPEG not to be marked JBRDEligible, got %+v", cmykInfo)
	}

	// 4. Truncated JPEG missing EOI -> rejected
	truncInfo := imgengine.InspectJPEG(baseJPG[:len(baseJPG)-4], true)
	if truncInfo.Valid {
		t.Fatalf("expected truncated JPEG missing EOI to fail validation: %+v", truncInfo)
	}

	// 5. Real PNG round-trip preserves exact PNG bytes (zero OxiPNG/pixel mutation)
	var pngBuf bytes.Buffer
	im := stdimg.NewRGBA(stdimg.Rect(0, 0, 16, 16))
	if err := stdpng.Encode(&pngBuf, im); err != nil {
		t.Fatal(err)
	}
	var compPNG, decPNG bytes.Buffer
	if _, err := eng.Compress(ctx, contract.CandidateSpec{Engine: imgengine.EngineName, Codec: "zstd", Level: "fast"}, bytes.NewReader(pngBuf.Bytes()), &compPNG, contract.ResourceBudget{}); err != nil {
		t.Fatalf("Compress PNG: %v", err)
	}
	if err := eng.Decompress(ctx, "zstd", bytes.NewReader(compPNG.Bytes()), &decPNG, contract.DecodeLimits{MaxDecompressedBytes: int64(pngBuf.Len())}); err != nil {
		t.Fatalf("Decompress PNG: %v", err)
	}
	if !bytes.Equal(decPNG.Bytes(), pngBuf.Bytes()) {
		t.Fatal("PNG round-trip altered bytes")
	}

	// 6. JBRD honest tool probe: missing binaries must return ErrJBRDUnavailable cleanly
	unavailableEng := imgengine.NewWithJBRD(codecs, imgengine.JBRDToolPaths{})
	var jOut bytes.Buffer
	if err := unavailableEng.Decompress(ctx, imgengine.CodecJXLJBRD, bytes.NewReader([]byte("dummy")), &jOut, contract.DecodeLimits{}); !errors.Is(err, imgengine.ErrJBRDUnavailable) {
		t.Fatalf("expected ErrJBRDUnavailable when binaries missing, got %v", err)
	}
}
