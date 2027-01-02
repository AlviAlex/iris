package generic

import (
	"context"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"iris/internal/detector"
	"iris/internal/engines/contract"
	imgengine "iris/internal/engines/image"
	"strings"
)

// CapabilityName identifies the shared Generic Binary Compression Capability.
// IMPORTANT: Per IRIS Component Ownership rules, this is a shared internal capability,
// NOT a fourth specialized engine, and never accepts objects belonging to Text, Image, or Video.
const CapabilityName = "generic"

// Capability provides reversible whole-stream compression/decompression for eligible binary formats
// such as SQLite databases, ELF binaries, PE/EXE binaries, raw binary dumps, and PDF documents.
type Capability struct {
	codecs *registry.Registry
	jbrd   imgengine.JBRDToolPaths
}

// New creates the shared Generic Binary Capability backed by the codec registry.
func New(codecs *registry.Registry) *Capability {
	return &Capability{
		codecs: codecs,
		jbrd:   imgengine.ProbeJBRDBinaries(),
	}
}

// Name returns the capability identifier recorded in representation metadata.
func (g *Capability) Name() string {
	return CapabilityName
}

// Supports returns true only for eligible binary, PDF document, or Store-ZIP objects outside Text/Image/Video.
func (g *Capability) Supports(det detector.DetectionResult) bool {
	if det.Outcome != "" && det.Outcome != detector.OutcomeSupportedCandidate {
		return false
	}
	if det.Category == detector.CategoryDocument && det.Format == "pdf" {
		return true
	}
	if det.Category == detector.CategoryArchive && det.Format == "zip" {
		return true
	}
	return det.Category == detector.CategoryBinary && !det.PreCompressed
}

// Candidates returns generic binary lossless compression candidates.
func (g *Capability) Candidates(_ context.Context, det detector.DetectionResult, origSize int64, requestedLevel string) ([]contract.CandidateSpec, error) {
	if !g.Supports(det) || origSize <= 0 {
		return nil, nil
	}
	lvl := strings.TrimSpace(strings.ToLower(requestedLevel))
	if lvl == "" || lvl == "auto" {
		lvl = "default"
	}
	var cands []contract.CandidateSpec
	if det.Format == "pdf" && g.jbrd.Available() {
		cands = append(cands, contract.CandidateSpec{
			Engine:      CapabilityName,
			Codec:       CodecPDFPartition,
			Level:       lvl,
			Priority:    80,
			Description: "reversible PDF stream partition (JBRD on DCTDecode JPEG streams + zstd)",
		})
	}
	if det.Format == "zip" {
		cands = append(cands, contract.CandidateSpec{
			Engine:      CapabilityName,
			Codec:       CodecZIPPartition,
			Level:       lvl,
			Priority:    80,
			Description: "reversible ZIP Store-entry partition (zstd on uncompressed entries)",
		})
	}
	cands = append(cands,
		contract.CandidateSpec{
			Engine:      CapabilityName,
			Codec:       "zstd",
			Level:       lvl,
			Priority:    60,
			Description: fmt.Sprintf("shared generic binary zstd (%s)", det.Format),
		},
	)
	if _, err := g.codecs.Get("brotli"); err == nil {
		cands = append(cands, contract.CandidateSpec{
			Engine:      CapabilityName,
			Codec:       "brotli",
			Level:       lvl,
			Priority:    40,
			Description: fmt.Sprintf("shared generic binary brotli comparison (%s)", det.Format),
		})
	}
	if _, err := g.codecs.Get("gzip"); err == nil {
		cands = append(cands, contract.CandidateSpec{
			Engine:      CapabilityName,
			Codec:       "gzip",
			Level:       lvl,
			Priority:    25,
			Description: fmt.Sprintf("shared generic binary gzip comparison (%s)", det.Format),
		})
	}
	return cands, nil
}

// Compress runs approved generic byte-stream compression without format-specific content mutation.
func (g *Capability) Compress(ctx context.Context, spec contract.CandidateSpec, r io.Reader, w io.Writer, _ contract.ResourceBudget) (contract.StageOutput, error) {
	codecName := spec.Codec
	if codecName == "" {
		codecName = "zstd"
	}
	if codecName == CodecPDFPartition {
		return CompressPDFPartition(ctx, g.codecs, g.jbrd, r, w, spec.Level)
	}
	if codecName == CodecZIPPartition {
		return CompressZIPPartition(ctx, g.codecs, r, w, spec.Level)
	}
	c, err := g.codecs.Get(codecName)
	if err != nil {
		return contract.StageOutput{}, fmt.Errorf("generic capability codec lookup: %w", err)
	}
	params, err := c.Compress(ctx, r, w, registry.CompressOptions{Level: spec.Level})
	if err != nil {
		return contract.StageOutput{}, err
	}
	return contract.StageOutput{
		Engine:              CapabilityName,
		TransformationID:    codecName + "-generic-stream",
		Codec:               codecName,
		CodecVersion:        c.Version(),
		EncoderSettings:     params,
		OutputFormat:        codecName,
		DecoderRequirements: c.Version(),
	}, nil
}

// Decompress restores exact original binary bytes within safety limits.
func (g *Capability) Decompress(ctx context.Context, codecName string, r io.Reader, w io.Writer, limits contract.DecodeLimits) error {
	if codecName == CodecPDFPartition {
		return DecompressPDFPartition(ctx, g.codecs, g.jbrd, r, w, limits)
	}
	if codecName == CodecZIPPartition {
		return DecompressZIPPartition(ctx, g.codecs, r, w, limits)
	}
	c, err := g.codecs.Get(codecName)
	if err != nil {
		return fmt.Errorf("generic capability codec lookup: %w", err)
	}
	return c.Decompress(ctx, r, w, registry.Limits{
		MaxDecompressedBytes: limits.MaxDecompressedBytes,
		MaxDecoderWindow:     limits.MaxDecoderWindow,
	})
}

