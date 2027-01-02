package benchmarks_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	gzipcodec "iris/internal/compression/gzip"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/engines/contract"
	videngine "iris/internal/engines/video"
	"testing"
	"time"
)

// TestM10MeasuredVideoV2Corpus benchmarks Video V2 raw-layout transforms (`v2-raw-zstd`, `zstd`, `gzip`)
// and probes external `ffmpeg` / `ffprobe` (`FFV1`/`x265`/`x264`) availability honestly per DEF-007.
func TestM10MeasuredVideoV2Corpus(t *testing.T) {
	ctx := context.Background()
	codecs := registry.New()
	zstdImpl := zstdcodec.New()
	gzipImpl := gzipcodec.New()
	_ = codecs.Register(zstdImpl)
	_ = codecs.Register(gzipImpl)

	eng := videngine.New(codecs)
	t.Logf("FFmpeg host availability (FFV1/x265/x264): available=%v", eng.FFmpegAvailable())

	// Build a realistic 64x64 60-frame Y4M sequence + trailing audit tag
	var y4mBuf bytes.Buffer
	y4mBuf.WriteString("YUV4MPEG2 W64 H64 F30:1 Ip A1:1 C420\n")
	frameBytes := 64*64 + 32*32*2
	for f := 0; f < 60; f++ {
		y4mBuf.WriteString("FRAME\n")
		for i := 0; i < frameBytes; i++ {
			y4mBuf.WriteByte(byte((i/64 + f) & 0x3F))
		}
	}
	y4mBytes := y4mBuf.Bytes()
	origSHA := sha256.Sum256(y4mBytes)

	layout, err := videngine.ParseY4MLayout(y4mBytes)
	if err != nil {
		t.Fatalf("ParseY4MLayout: %v", err)
	}

	// Compare v2-raw-zstd (fast, default, best) vs whole-stream zstd & gzip
	for _, lvl := range []string{"fast", "default", "best"} {
		var comp bytes.Buffer
		t0 := time.Now()
		if _, err := eng.CompressRawWithLayout(ctx, videngine.CodecV2RawZstd, y4mBytes, layout, lvl, &comp); err != nil {
			t.Fatalf("V2 compress (%s): %v", lvl, err)
		}
		encDur := time.Since(t0)

		var dec bytes.Buffer
		t1 := time.Now()
		if err := eng.Decompress(ctx, videngine.CodecV2RawZstd, bytes.NewReader(comp.Bytes()), &dec, contract.DecodeLimits{MaxDecompressedBytes: int64(len(y4mBytes))}); err != nil {
			t.Fatalf("V2 decompress (%s): %v", lvl, err)
		}
		decDur := time.Since(t1)

		if sha256.Sum256(dec.Bytes()) != origSHA {
			t.Fatalf("SHA mismatch V2 %s", lvl)
		}
		t.Logf("MR | fixture=y4m_64x64_60f | variant=v2-raw-zstd-%s | orig=%d | stored=%d | ratio=%.4f | enc=%s | dec=%s | sha256=EXACT",
			lvl, len(y4mBytes), comp.Len(), float64(comp.Len())/float64(len(y4mBytes)), encDur.Round(time.Microsecond), decDur.Round(time.Microsecond))
	}

	if eng.FFmpegAvailable() {
		for _, codec := range []string{videngine.CodecV2RawFFV1, videngine.CodecV2RawX265} {
			var comp, dec bytes.Buffer
			t0 := time.Now()
			if _, err := eng.CompressRawWithLayout(ctx, codec, y4mBytes, layout, "", &comp); err != nil {
				t.Fatalf("V2 compress (%s): %v", codec, err)
			}
			encDur := time.Since(t0)

			t1 := time.Now()
			if err := eng.Decompress(ctx, codec, bytes.NewReader(comp.Bytes()), &dec, contract.DecodeLimits{MaxDecompressedBytes: int64(len(y4mBytes))}); err != nil {
				t.Fatalf("V2 decompress (%s): %v", codec, err)
			}
			decDur := time.Since(t1)
			if sha256.Sum256(dec.Bytes()) != origSHA || !bytes.Equal(dec.Bytes(), y4mBytes) {
				t.Fatalf("SHA/byte mismatch V2 %s", codec)
			}
			t.Logf("MR | fixture=y4m_64x64_60f | variant=%s | orig=%d | stored=%d | ratio=%.4f | enc=%s | dec=%s | sha256=EXACT",
				codec, len(y4mBytes), comp.Len(), float64(comp.Len())/float64(len(y4mBytes)), encDur.Round(time.Microsecond), decDur.Round(time.Microsecond))
		}
	}

	for _, c := range []registry.Codec{zstdImpl, gzipImpl} {
		var comp, dec bytes.Buffer
		t0 := time.Now()
		_, _ = c.Compress(ctx, bytes.NewReader(y4mBytes), &comp, registry.CompressOptions{Level: "default"})
		encDur := time.Since(t0)
		t1 := time.Now()
		_ = c.Decompress(ctx, bytes.NewReader(comp.Bytes()), &dec, registry.Limits{MaxDecompressedBytes: int64(len(y4mBytes))})
		decDur := time.Since(t1)
		if sha256.Sum256(dec.Bytes()) != origSHA {
			t.Fatalf("SHA mismatch %s", c.Name())
		}
		t.Logf("MR | fixture=y4m_64x64_60f | variant=%s-whole-stream | orig=%d | stored=%d | ratio=%.4f | enc=%s | dec=%s | sha256=EXACT",
			c.Name(), len(y4mBytes), comp.Len(), float64(comp.Len())/float64(len(y4mBytes)), encDur.Round(time.Microsecond), decDur.Round(time.Microsecond))
	}
	_ = fmt.Sprintf("")
}

