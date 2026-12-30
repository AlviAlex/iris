package benchmarks_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	stdimg "image"
	"image/color"
	stdjpeg "image/jpeg"
	stdpng "image/png"
	gzipcodec "iris/internal/compression/gzip"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	imgengine "iris/internal/engines/image"
	"testing"
	"time"
)

// TestM8MeasuredImageCorpus benchmarks lossless whole-file wrappers (Zstd, Gzip) across TIFF, PNG, and JPEG
// and probes JBRD binary availability cleanly per DEF-007.
func TestM8MeasuredImageCorpus(t *testing.T) {
	ctx := context.Background()
	zstdImpl := zstdcodec.New()
	gzipImpl := gzipcodec.New()
	jbrd := imgengine.ProbeJBRDBinaries()
	t.Logf("JBRD host availability (cjxl/djxl): available=%v", jbrd.Available())

	// Build deterministic test images
	im := stdimg.NewRGBA(stdimg.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			im.SetRGBA(x, y, color.RGBA{R: uint8((x * 2) % 255), G: uint8((y * 2) % 255), B: uint8((x + y) % 255), A: 255})
		}
	}
	var pngBuf, jpgBuf bytes.Buffer
	_ = stdpng.Encode(&pngBuf, im)
	_ = stdjpeg.Encode(&jpgBuf, im, &stdjpeg.Options{Quality: 90})
	tiffUncompressed := append([]byte{'I', 'I', '*', 0x00, 0x08, 0x00, 0x00, 0x00}, bytes.Repeat([]byte{0x20, 0x40, 0x80, 0xFF}, 8192)...)

	corpus := map[string][]byte{
		"tiff_uncompressed_32k": tiffUncompressed,
		"png_encoded":           pngBuf.Bytes(),
		"jpeg_baseline_q90":     jpgBuf.Bytes(),
	}

	variants := []struct {
		label string
		codec registry.Codec
		opts  registry.CompressOptions
	}{
		{label: "zstd-default", codec: zstdImpl, opts: registry.CompressOptions{Level: "default"}},
		{label: "zstd-best", codec: zstdImpl, opts: registry.CompressOptions{Level: "best"}},
		{label: "gzip-default", codec: gzipImpl, opts: registry.CompressOptions{Level: "default"}},
	}

	for name, raw := range corpus {
		origSHA := sha256.Sum256(raw)
		for _, v := range variants {
			var comp bytes.Buffer
			t0 := time.Now()
			if _, err := v.codec.Compress(ctx, bytes.NewReader(raw), &comp, v.opts); err != nil {
				t.Fatalf("%s/%s compress: %v", name, v.label, err)
			}
			encDur := time.Since(t0)

			var dec bytes.Buffer
			t1 := time.Now()
			if err := v.codec.Decompress(ctx, bytes.NewReader(comp.Bytes()), &dec, registry.Limits{MaxDecompressedBytes: int64(len(raw))}); err != nil {
				t.Fatalf("%s/%s decompress: %v", name, v.label, err)
			}
			decDur := time.Since(t1)

			if sha256.Sum256(dec.Bytes()) != origSHA || !bytes.Equal(dec.Bytes(), raw) {
				t.Fatalf("%s/%s exact-byte SHA-256 verification FAILED", name, v.label)
			}
			ratio := float64(comp.Len()) / float64(len(raw))
			beneficial := comp.Len() < len(raw)
			t.Logf("MR | fixture=%s | variant=%s | orig=%d | stored=%d | ratio=%.4f | smaller=%v | enc=%s | dec=%s | sha256=EXACT",
				name, v.label, len(raw), comp.Len(), ratio, beneficial, encDur.Round(time.Microsecond), decDur.Round(time.Microsecond))
		}
	}

	if jbrd.Available() {
		photo := stdimg.NewRGBA(stdimg.Rect(0, 0, 512, 512))
		for y := 0; y < 512; y++ {
			for x := 0; x < 512; x++ {
				photo.SetRGBA(x, y, color.RGBA{
					R: uint8((x*255)/512 + ((x^y)&15)),
					G: uint8((y*255)/512 + (((x*3)^y)&15)),
					B: uint8(((x+y)*127)/1024 + ((x*y)&31)),
					A: 255,
				})
			}
		}
		var photoBuf bytes.Buffer
		_ = stdjpeg.Encode(&photoBuf, photo, &stdjpeg.Options{Quality: 90})

		for label, raw := range map[string][]byte{
			"jpeg_baseline_q90":    jpgBuf.Bytes(),
			"jpeg_photo_512x512":   photoBuf.Bytes(),
		} {
			origSHA := sha256.Sum256(raw)
			var comp, dec bytes.Buffer
			t0 := time.Now()
			if err := jbrd.CompressJBRD(ctx, bytes.NewReader(raw), &comp); err != nil {
				t.Fatalf("%s/jxl-jbrd compress: %v", label, err)
			}
			encDur := time.Since(t0)

			t1 := time.Now()
			if err := jbrd.DecompressJBRD(ctx, bytes.NewReader(comp.Bytes()), &dec, int64(len(raw))); err != nil {
				t.Fatalf("%s/jxl-jbrd decompress: %v", label, err)
			}
			decDur := time.Since(t1)

			if sha256.Sum256(dec.Bytes()) != origSHA || !bytes.Equal(dec.Bytes(), raw) {
				t.Fatalf("%s/jxl-jbrd exact-byte SHA-256 verification FAILED", label)
			}
			t.Logf("MR | fixture=%s | variant=jxl-jbrd | orig=%d | stored=%d | ratio=%.4f | smaller=%v | enc=%s | dec=%s | sha256=EXACT",
				label, len(raw), comp.Len(), float64(comp.Len())/float64(len(raw)), comp.Len() < len(raw), encDur.Round(time.Microsecond), decDur.Round(time.Microsecond))
		}
	}
}

