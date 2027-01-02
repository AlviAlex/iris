package brotli_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"iris/internal/compression/brotli"
	"iris/internal/compression/registry"
	"strings"
	"testing"
)

func TestBrotliLevelsAndLimits(t *testing.T) {
	ctx := context.Background()
	c := brotli.New()
	if c.Name() != "brotli" {
		t.Fatalf("expected name brotli, got %q", c.Name())
	}

	orig := []byte(strings.Repeat(`{"service":"iris","ok":true,"msg":"lossless"}`+"\n", 120))
	origSum := sha256.Sum256(orig)

	for _, lvl := range []string{"fast", "default", "better", "best"} {
		t.Run("level_"+lvl, func(t *testing.T) {
			var comp bytes.Buffer
			params, err := c.Compress(ctx, bytes.NewReader(orig), &comp, registry.CompressOptions{Level: lvl})
			if err != nil {
				t.Fatalf("Compress(%s): %v", lvl, err)
			}
			if params["level"] != lvl || comp.Len() >= len(orig) {
				t.Fatalf("unexpected params=%+v compLen=%d", params, comp.Len())
			}
			var dec bytes.Buffer
			if err := c.Decompress(ctx, bytes.NewReader(comp.Bytes()), &dec, registry.Limits{MaxDecompressedBytes: int64(len(orig))}); err != nil {
				t.Fatalf("Decompress(%s): %v", lvl, err)
			}
			if sha256.Sum256(dec.Bytes()) != origSum || !bytes.Equal(dec.Bytes(), orig) {
				t.Fatalf("brotli round-trip mismatch at level %s", lvl)
			}
		})
	}

	// Oversized DecodeLimits rejection check
	var comp bytes.Buffer
	_, _ = c.Compress(ctx, bytes.NewReader(orig), &comp, registry.CompressOptions{Level: "fast"})
	var dec bytes.Buffer
	if err := c.Decompress(ctx, bytes.NewReader(comp.Bytes()), &dec, registry.Limits{MaxDecompressedBytes: 64}); err == nil {
		t.Fatal("expected DecodeLimits ceiling rejection for brotli")
	}
}
