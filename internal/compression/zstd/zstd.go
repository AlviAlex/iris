package zstdcodec

import (
	"context"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"strings"

	"github.com/klauspost/compress/zstd"
)

const (
	CodecName    = "zstd"
	CodecVersion = "klauspost/compress-v1.19.2"

	defaultMaxDecoderMemory = uint64(128 << 20) // 128 MiB
	defaultMaxDecoderWindow = uint64(64 << 20)  // 64 MiB
)

// Codec implements registry.Codec using klauspost/compress/zstd.
type Codec struct{}

// New creates a new Zstandard codec instance.
func New() *Codec {
	return &Codec{}
}

func (c *Codec) Name() string {
	return CodecName
}

func (c *Codec) Version() string {
	return CodecVersion
}

// ResolveLevel maps a human-readable level name to a klauspost zstd.EncoderLevel.
func ResolveLevel(level string) (string, zstd.EncoderLevel, error) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "default":
		return "default", zstd.SpeedDefault, nil
	case "fast", "fastest":
		return "fast", zstd.SpeedFastest, nil
	case "better":
		return "better", zstd.SpeedBetterCompression, nil
	case "best":
		return "best", zstd.SpeedBestCompression, nil
	default:
		return "", 0, fmt.Errorf("unsupported zstd level %q (valid: fast, default, better, best)", level)
	}
}

// Compress streams raw bytes from r into a Zstandard frame with CRC enabled.
func (c *Codec) Compress(ctx context.Context, r io.Reader, w io.Writer, opts registry.CompressOptions) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	resolvedName, level, err := ResolveLevel(opts.Level)
	if err != nil {
		return nil, err
	}

	encOpts := []zstd.EOption{
		zstd.WithEncoderLevel(level),
		zstd.WithEncoderCRC(true),
	}
	params := map[string]string{
		"level": resolvedName,
		"crc":   "true",
	}
	if len(opts.Dictionary) > 0 {
		encOpts = append(encOpts, zstd.WithEncoderDict(opts.Dictionary))
		params["dict"] = "true"
	}

	enc, err := zstd.NewWriter(w, encOpts...)
	if err != nil {
		return nil, fmt.Errorf("init zstd writer: %w", err)
	}

	if _, err := registry.CopyCtx(ctx, enc, r); err != nil {
		_ = enc.Close()
		return nil, fmt.Errorf("zstd compress stream: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("finalize zstd stream: %w", err)
	}

	return params, nil
}

// BuildDictionary builds a raw Zstandard dictionary from representative sample byte slices.
func BuildDictionary(id uint32, samples [][]byte, level string) ([]byte, error) {
	if len(samples) == 0 {
		return nil, fmt.Errorf("cannot build zstd dictionary from zero samples")
	}
	_, encLvl, err := ResolveLevel(level)
	if err != nil {
		encLvl = zstd.SpeedDefault
	}
	var total int
	for _, s := range samples {
		total += len(s)
	}
	if total < 256 {
		return nil, fmt.Errorf("insufficient dictionary sample history (%d bytes; need >= 256)", total)
	}
	// Reserve up to the first half (capped at 32 KiB) for BuildDict History so Contents retains literals for entropy table construction.
	historyCap := total / 2
	if historyCap > 32*1024 {
		historyCap = 32 * 1024
	}
	var history []byte
	splitIdx := 0
	for i, s := range samples {
		if len(history) >= historyCap && i > 0 {
			splitIdx = i
			break
		}
		history = append(history, s...)
		splitIdx = i + 1
	}
	contents := samples[splitIdx:]
	if len(contents) == 0 {
		contents = samples
	}
	return zstd.BuildDict(zstd.BuildDictOptions{
		ID:         id,
		Contents:   contents,
		History:    history,
		CompatV155: true,
		Level:      encLvl,
	})
}

// Decompress streams a Zstandard frame from r into w while enforcing decoder memory,
// window, and maximum decompressed output limits.
func (c *Codec) Decompress(ctx context.Context, r io.Reader, w io.Writer, limits registry.Limits) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	maxMem := limits.MaxDecoderWindow
	if maxMem == 0 {
		maxMem = defaultMaxDecoderMemory
	}
	maxWin := defaultMaxDecoderWindow
	if maxMem < maxWin {
		maxWin = maxMem
	}

	decOpts := []zstd.DOption{
		zstd.WithDecoderMaxMemory(maxMem),
		zstd.WithDecoderMaxWindow(maxWin),
		zstd.IgnoreChecksum(false),
	}
	if len(limits.Dictionary) > 0 {
		decOpts = append(decOpts, zstd.WithDecoderDicts(limits.Dictionary))
	}

	dec, err := zstd.NewReader(r, decOpts...)
	if err != nil {
		return fmt.Errorf("init zstd reader: %w", err)
	}
	defer dec.Close()

	var src io.Reader = dec
	if limits.MaxDecompressedBytes > 0 {
		src = io.LimitReader(dec, limits.MaxDecompressedBytes+1)
	}

	written, err := registry.CopyCtx(ctx, w, src)
	if err != nil {
		return fmt.Errorf("zstd decompress stream: %w", err)
	}
	if limits.MaxDecompressedBytes > 0 && written > limits.MaxDecompressedBytes {
		return fmt.Errorf("decompressed output exceeded limit (%d bytes)", limits.MaxDecompressedBytes)
	}
	return nil
}

