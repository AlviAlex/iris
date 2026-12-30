package video_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/engines/contract"
	videngine "iris/internal/engines/video"
	"testing"
)

func TestVideoV2RawDirtyPaddingGapsTrailingAndValidation(t *testing.T) {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	eng := videngine.New(codecs)
	ctx := context.Background()

	// Build a strided raw-video buffer containing:
	// - 16-byte custom binary header
	// - 4 frames, each with:
	//   - Y plane: 8 rows, 16 valid bytes + 8 DIRTY non-zero stride pad bytes (stride 24) = 192 B
	//   - 12-byte custom inter-plane gap ("GAP-DATA-012")
	//   - UV plane: 4 rows, 8 valid bytes + 4 dirty pad bytes (stride 12) = 48 B
	//   -> FrameStride = 252 B
	// - 25 trailing non-pixel bytes after the last frame
	var orig bytes.Buffer
	orig.WriteString("CUSTOM-RAW-HDR16")
	for f := 0; f < 4; f++ {
		for r := 0; r < 8; r++ {
			orig.Write(bytes.Repeat([]byte{byte(0x10 + (r+f)%4)}, 16))
			orig.Write([]byte{0xDE, 0xAD, 0xBE, 0xEF, byte(r), byte(f), 0xCA, 0xFE}) // dirty stride padding!
		}
		orig.WriteString("GAP-DATA-012")
		for r := 0; r < 4; r++ {
			orig.Write(bytes.Repeat([]byte{byte(0x80 + r)}, 8))
			orig.Write([]byte{0xFA, 0xCE, byte(r), byte(f)}) // dirty stride padding!
		}
	}
	orig.WriteString("TRAILING-TIMECODE-BYTES!!")

	origBytes := orig.Bytes()
	origSHA := sha256.Sum256(origBytes)

	layout := videngine.RawVideoLayout{
		Width:        16,
		Height:       8,
		PixelFormat:  "yuv420p-custom",
		ChromaFormat: "4:2:0",
		BitDepth:     8,
		Interlacing:  "progressive",
		FrameCount:   4,
		HeaderBytes:  16,
		FrameStride:  252,
		Planes: []videngine.PlaneLayout{
			{Name: "Y", Offset: 0, Stride: 24, RowCount: 8, ValidBytesPerRow: 16, PixelPacking: "planar-8bit", BitDepth: 8, Endianness: "none"},
			{Name: "UV", Offset: 204, Stride: 12, RowCount: 4, ValidBytesPerRow: 8, PixelPacking: "planar-8bit", BitDepth: 8, Endianness: "none"},
		},
	}

	var comp bytes.Buffer
	stage, err := eng.CompressRawWithLayout(ctx, videngine.CodecV2RawZstd, origBytes, layout, "default", &comp)
	if err != nil {
		t.Fatalf("CompressRawWithLayout: %v", err)
	}
	if stage.Codec != videngine.CodecV2RawZstd {
		t.Fatalf("expected codec %s, got %s", videngine.CodecV2RawZstd, stage.Codec)
	}
	if comp.Len() >= len(origBytes) {
		t.Fatalf("expected V2 raw compression reduction: orig=%d comp=%d", len(origBytes), comp.Len())
	}

	var restored bytes.Buffer
	if err := eng.Decompress(ctx, videngine.CodecV2RawZstd, bytes.NewReader(comp.Bytes()), &restored, contract.DecodeLimits{
		MaxDecompressedBytes: int64(len(origBytes)),
	}); err != nil {
		t.Fatalf("Decompress V2: %v", err)
	}
	if sha256.Sum256(restored.Bytes()) != origSHA || !bytes.Equal(restored.Bytes(), origBytes) {
		t.Fatal("V2 dirty stride padding / gaps / trailing bytes exact SHA-256 mismatch")
	}

	// Reject overlapping planes
	badOverlap := layout
	badOverlap.Planes = []videngine.PlaneLayout{
		{Name: "Y", Offset: 0, Stride: 24, RowCount: 8, ValidBytesPerRow: 16},
		{Name: "U", Offset: 100, Stride: 12, RowCount: 4, ValidBytesPerRow: 8},
	}
	if err := videngine.ValidateRawLayout(int64(len(origBytes)), badOverlap); err == nil {
		t.Fatal("expected ValidateRawLayout to reject overlapping planes")
	}

	// Reject headerless raw bytes without trusted layout metadata (ErrMissingRawLayout)
	var headerlessOut bytes.Buffer
	if _, err := eng.Compress(ctx, contract.CandidateSpec{Engine: videngine.EngineName, Codec: videngine.CodecV2RawZstd}, bytes.NewReader(bytes.Repeat([]byte{0x42}, 512)), &headerlessOut, contract.ResourceBudget{}); err == nil {
		t.Fatal("expected VideoEngine to reject headerless raw bytes without trusted layout")
	}

	// Honest FFmpeg availability check (DEF-007)
	if !eng.FFmpegAvailable() {
		var ffOut bytes.Buffer
		if _, err := eng.CompressRawWithLayout(ctx, videngine.CodecV2RawFFV1, origBytes, layout, "", &ffOut); !errors.Is(err, videngine.ErrFFmpegUnavailable) {
			t.Fatalf("expected ErrFFmpegUnavailable when ffmpeg missing, got %v", err)
		}
	}
}

