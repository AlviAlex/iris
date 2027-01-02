package brotli

import (
	"context"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"strings"

	cbrotli "github.com/andybalholm/brotli"
)

const (
	CodecName    = "brotli"
	CodecVersion = "andybalholm-brotli-v1.3.0"

	defaultMaxDecompressBytes int64 = 512 << 20
)

// Codec implements lossless Brotli compression/decompression behind the IRIS Codec contract.
type Codec struct{}

// New creates a new Brotli Codec instance.
func New() *Codec {
	return &Codec{}
}

func (c *Codec) Name() string {
	return CodecName
}

func (c *Codec) Version() string {
	return CodecVersion
}

// ResolveQuality maps IRIS symbolic compression levels to Brotli quality settings (0..11).
func ResolveQuality(level string) (int, string, error) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "auto", "default":
		return 5, "default", nil
	case "fast":
		return 2, "fast", nil
	case "better":
		return 7, "better", nil
	case "best":
		return 9, "best", nil
	default:
		return 0, "", fmt.Errorf("unsupported brotli compression level %q", level)
	}
}

func (c *Codec) Compress(ctx context.Context, r io.Reader, w io.Writer, opts registry.CompressOptions) (map[string]string, error) {
	q, resolved, err := ResolveQuality(opts.Level)
	if err != nil {
		return nil, err
	}

	bw := cbrotli.NewWriterLevel(w, q)
	if _, err := registry.CopyCtx(ctx, bw, r); err != nil {
		_ = bw.Close()
		return nil, fmt.Errorf("brotli compress stream: %w", err)
	}
	if err := bw.Close(); err != nil {
		return nil, fmt.Errorf("brotli finalize stream: %w", err)
	}
	return map[string]string{
		"level":   resolved,
		"quality": fmt.Sprintf("%d", q),
	}, nil
}

func (c *Codec) Decompress(ctx context.Context, r io.Reader, w io.Writer, limits registry.Limits) error {
	maxOut := limits.MaxDecompressedBytes
	if maxOut <= 0 {
		maxOut = defaultMaxDecompressBytes
	}

	br := cbrotli.NewReader(r)
	limited := io.LimitReader(br, maxOut+1)
	written, err := registry.CopyCtx(ctx, w, limited)
	if err != nil {
		return fmt.Errorf("brotli decompress stream: %w", err)
	}
	if written > maxOut {
		return fmt.Errorf("brotli decompressed output exceeded hard limit (%d bytes)", maxOut)
	}
	return nil
}
