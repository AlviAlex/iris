package gzipcodec

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"strings"
)

const (
	CodecName    = "gzip"
	CodecVersion = "stdlib-compress/gzip-go1"
)

// Codec implements registry.Codec using Go standard library DEFLATE/Gzip as a baseline comparison codec.
type Codec struct{}

// New creates a new Gzip baseline codec instance.
func New() *Codec {
	return &Codec{}
}

func (c *Codec) Name() string {
	return CodecName
}

func (c *Codec) Version() string {
	return CodecVersion
}

// ResolveLevel maps IRIS level names to stdlib compress/gzip compression levels.
func ResolveLevel(level string) (string, int, error) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "default":
		return "default", gzip.DefaultCompression, nil
	case "fast", "fastest":
		return "fast", gzip.BestSpeed, nil
	case "better":
		return "better", 6, nil
	case "best":
		return "best", gzip.BestCompression, nil
	default:
		return "", 0, fmt.Errorf("unsupported gzip level %q", level)
	}
}

// Compress streams bytes into a gzip stream with bounded buffering.
func (c *Codec) Compress(ctx context.Context, r io.Reader, w io.Writer, opts registry.CompressOptions) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolvedName, lvl, err := ResolveLevel(opts.Level)
	if err != nil {
		return nil, err
	}

	gw, err := gzip.NewWriterLevel(w, lvl)
	if err != nil {
		return nil, fmt.Errorf("init gzip writer: %w", err)
	}
	if _, err := registry.CopyCtx(ctx, gw, r); err != nil {
		_ = gw.Close()
		return nil, fmt.Errorf("gzip compress stream: %w", err)
	}
	if err := gw.Close(); err != nil {
		return nil, fmt.Errorf("finalize gzip stream: %w", err)
	}

	return map[string]string{
		"level": resolvedName,
	}, nil
}

// Decompress streams gzip bytes back into original raw bytes within strict output caps.
func (c *Codec) Decompress(ctx context.Context, r io.Reader, w io.Writer, limits registry.Limits) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	gr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("init gzip reader: %w", err)
	}
	defer gr.Close()

	var src io.Reader = gr
	if limits.MaxDecompressedBytes > 0 {
		src = io.LimitReader(gr, limits.MaxDecompressedBytes+1)
	}
	written, err := registry.CopyCtx(ctx, w, src)
	if err != nil {
		return fmt.Errorf("gzip decompress stream: %w", err)
	}
	if limits.MaxDecompressedBytes > 0 && written > limits.MaxDecompressedBytes {
		return fmt.Errorf("decompressed gzip output exceeded limit (%d bytes)", limits.MaxDecompressedBytes)
	}
	return nil
}

