package zstdcodec_test

import (
	"bytes"
	"context"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"strings"
	"testing"
)

func TestZstdLevelsAndLimits(t *testing.T) {
	ctx := context.Background()
	c := zstdcodec.New()

	// Preserve exact CRLF, trailing spaces, BOM/no-BOM, no normalization
	raw := []byte(strings.Repeat("2026-12-13T19:00:00Z\tINFO\t{\"user\":\"alvin\",\"items\":[1,2,3]}  \r\n", 500))

	for _, lvl := range []string{"fast", "default", "better", "best"} {
		t.Run("level_"+lvl, func(t *testing.T) {
			var comp bytes.Buffer
			params, err := c.Compress(ctx, bytes.NewReader(raw), &comp, registry.CompressOptions{Level: lvl})
			if err != nil {
				t.Fatalf("Compress(%s): %v", lvl, err)
			}
			if params["level"] != lvl {
				t.Fatalf("expected resolved level %q, got %q", lvl, params["level"])
			}
			if comp.Len() >= len(raw) {
				t.Fatalf("expected compressed size < raw size (%d >= %d)", comp.Len(), len(raw))
			}

			var decomp bytes.Buffer
			err = c.Decompress(ctx, bytes.NewReader(comp.Bytes()), &decomp, registry.Limits{
				MaxDecompressedBytes: int64(len(raw)),
			})
			if err != nil {
				t.Fatalf("Decompress(%s): %v", lvl, err)
			}
			if !bytes.Equal(decomp.Bytes(), raw) {
				t.Fatalf("round-trip byte mismatch for level %s", lvl)
			}

			// Enforce max decompressed bytes limit
			var limited bytes.Buffer
			err = c.Decompress(ctx, bytes.NewReader(comp.Bytes()), &limited, registry.Limits{
				MaxDecompressedBytes: 100,
			})
			if err == nil {
				t.Fatal("expected limit exceeded error, got nil")
			}

			// Reject corrupted compressed frame
			corrupt := append([]byte(nil), comp.Bytes()...)
			corrupt[len(corrupt)/2] ^= 0xFF
			var badOut bytes.Buffer
			if err := c.Decompress(ctx, bytes.NewReader(corrupt), &badOut, registry.Limits{}); err == nil {
				t.Fatal("expected decompression error on corrupt payload, got nil")
			}
		})
	}
}

