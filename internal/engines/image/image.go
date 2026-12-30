package image

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"iris/internal/detector"
	"iris/internal/engines/contract"
	"strings"
)

const EngineName = "image"

// Engine owns lossless reversible transformations for explicitly supported image formats
// (TIFF, PNG, JPEG, WebP, GIF, AVIF), strictly preserving EXIF, ICC profiles, chunks, and every original byte.
type Engine struct {
	codecs *registry.Registry
	jbrd   JBRDToolPaths
}

// New creates an Image Processing Engine backed by the given codec registry and probes host JBRD tools.
func New(codecs *registry.Registry) *Engine {
	return &Engine{
		codecs: codecs,
		jbrd:   ProbeJBRDBinaries(),
	}
}

// NewWithJBRD creates an Image Engine with explicit JBRD binary tool paths (for testing or custom installs).
func NewWithJBRD(codecs *registry.Registry, jbrd JBRDToolPaths) *Engine {
	return &Engine{
		codecs: codecs,
		jbrd:   jbrd,
	}
}

// Name returns the canonical identifier of the Image Processing Engine.
func (e *Engine) Name() string {
	return EngineName
}

// JBRDAvailable reports whether cjxl/djxl lossless JPEG bitstream reconstruction tools are present on host.
func (e *Engine) JBRDAvailable() bool {
	return e.jbrd.Available()
}

// Supports returns true if the analyzed object is an eligible image format.
func (e *Engine) Supports(det detector.DetectionResult) bool {
	if det.Outcome != "" && det.Outcome != detector.OutcomeSupportedCandidate {
		return false
	}
	if det.Category != detector.CategoryImage {
		return false
	}
	switch det.Format {
	case "jpeg", "png", "tiff", "webp", "gif", "avif":
		return true
	default:
		return false
	}
}

// Candidates returns eligible lossless image transformation candidates without proposing pixel-only
// mutating tools (such as OxiPNG, Zopfli PNG recompression, or lossy quantization).
func (e *Engine) Candidates(_ context.Context, det detector.DetectionResult, origSize int64, requestedLevel string) ([]contract.CandidateSpec, error) {
	if !e.Supports(det) || origSize <= 0 {
		return nil, nil
	}
	lvl := strings.TrimSpace(strings.ToLower(requestedLevel))
	if det.Format == "jpeg" && e.jbrd.Available() {
		cands := []contract.CandidateSpec{
			{
				Engine:      EngineName,
				Codec:       CodecJXLJBRD,
				Level:       "lossless_jpeg=1",
				Priority:    85,
				Description: "JPEG XL lossless JPEG bitstream reconstruction (JBRD)",
			},
		}
		if lvl != "" {
			if lvl == "auto" {
				lvl = "default"
			}
			cands = append(cands, contract.CandidateSpec{
				Engine:      EngineName,
				Codec:       "zstd",
				Level:       lvl,
				Priority:    40,
				Description: "byte-exact JPEG whole-file zstd wrapper",
			})
		}
		return cands, nil
	}

	if det.PreCompressed && lvl == "" {
		return nil, nil
	}
	if lvl == "" || lvl == "auto" {
		lvl = "default"
	}

	cands := []contract.CandidateSpec{
		{
			Engine:      EngineName,
			Codec:       "zstd",
			Level:       lvl,
			Priority:    55,
			Description: fmt.Sprintf("byte-exact image whole-file wrapper zstd (%s)", det.Format),
		},
	}
	if _, err := e.codecs.Get("gzip"); err == nil {
		cands = append(cands, contract.CandidateSpec{
			Engine:      EngineName,
			Codec:       "gzip",
			Level:       lvl,
			Priority:    25,
			Description: fmt.Sprintf("byte-exact image whole-file baseline gzip (%s)", det.Format),
		})
	}
	return cands, nil
}

// Compress validates leading image container bytes without modifying them, then encodes a lossless reversible stream.
func (e *Engine) Compress(ctx context.Context, spec contract.CandidateSpec, r io.Reader, w io.Writer, _ contract.ResourceBudget) (contract.StageOutput, error) {
	br := bufio.NewReaderSize(r, 8192)
	header, err := br.Peek(8192)
	if err != nil && err != io.EOF && err != bufio.ErrBufferFull && len(header) == 0 {
		return contract.StageOutput{}, fmt.Errorf("image header peek: %w", err)
	}
	if err := validateImageHeader(header); err != nil {
		return contract.StageOutput{}, err
	}

	codecName := spec.Codec
	if codecName == "" {
		codecName = "zstd"
	}

	if codecName == CodecJXLJBRD {
		if err := e.jbrd.CompressJBRD(ctx, br, w); err != nil {
			return contract.StageOutput{}, err
		}
		return contract.StageOutput{
			Engine:              EngineName,
			TransformationID:    CodecJXLJBRD,
			Codec:               CodecJXLJBRD,
			CodecVersion:        e.jbrd.Version(),
			EncoderSettings:     map[string]string{"lossless_jpeg": "1"},
			OutputFormat:        "jxl",
			DecoderRequirements: e.jbrd.Version(),
		}, nil
	}

	c, err := e.codecs.Get(codecName)
	if err != nil {
		return contract.StageOutput{}, fmt.Errorf("image engine codec lookup: %w", err)
	}
	params, err := c.Compress(ctx, br, w, registry.CompressOptions{Level: spec.Level})
	if err != nil {
		return contract.StageOutput{}, err
	}
	return contract.StageOutput{
		Engine:              EngineName,
		TransformationID:    codecName + "-image-wrapper",
		Codec:               codecName,
		CodecVersion:        c.Version(),
		EncoderSettings:     params,
		OutputFormat:        codecName,
		DecoderRequirements: c.Version(),
	}, nil
}

// Decompress restores exact original image bytes within strict safety limits.
func (e *Engine) Decompress(ctx context.Context, codecName string, r io.Reader, w io.Writer, limits contract.DecodeLimits) error {
	if codecName == CodecJXLJBRD {
		return e.jbrd.DecompressJBRD(ctx, r, w, limits.MaxDecompressedBytes)
	}
	c, err := e.codecs.Get(codecName)
	if err != nil {
		return fmt.Errorf("image engine codec lookup: %w", err)
	}
	return c.Decompress(ctx, r, w, registry.Limits{
		MaxDecompressedBytes: limits.MaxDecompressedBytes,
		MaxDecoderWindow:     limits.MaxDecoderWindow,
	})
}
