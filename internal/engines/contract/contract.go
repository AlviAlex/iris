package contract

import (
	"context"
	"errors"
	"io"
	"iris/internal/detector"
	"iris/internal/manifest"
)

// ErrUnsupportedVariant indicates a specialized engine candidate safely declined an unsupported sub-variant
// before activation so the controller/gateway can retain identity without failing the job.
var ErrUnsupportedVariant = errors.New("unsupported variant for candidate codec")

// ResourceBudget constrains compute and memory resources for an engine compression pass.
type ResourceBudget struct {
	MaxMemoryBytes    int64
	CPUTimeoutSeconds int
}

// DecodeLimits enforces hard output and decoder memory ceilings during decompression.
type DecodeLimits struct {
	MaxDecompressedBytes int64
	MaxDecoderWindow     uint64
	DictionaryBytes      []byte
}

// CandidateSpec describes an eligible transformation candidate returned by an engine.
type CandidateSpec struct {
	Engine          string                  `json:"engine"`
	Codec           string                  `json:"codec"`
	Level           string                  `json:"level"`
	Priority        int                     `json:"priority"`
	Description     string                  `json:"description,omitempty"`
	DictionaryRef   *manifest.DictionaryDep `json:"dictionary_ref,omitempty"`
	DictionaryBytes []byte                  `json:"-"`
}

// StageOutput captures the deterministic pipeline stage facts produced by an engine execution.
type StageOutput struct {
	Engine              string                   `json:"engine"`
	TransformationID    string                   `json:"transformation_id"`
	Codec               string                   `json:"codec"`
	CodecVersion        string                   `json:"codec_version"`
	EncoderSettings     map[string]string        `json:"encoder_settings,omitempty"`
	OutputFormat        string                   `json:"output_format"`
	DecoderRequirements string                   `json:"decoder_requirements"`
	DictionaryDeps      []manifest.DictionaryDep `json:"dictionary_deps,omitempty"`
}

// Engine defines the canonical streaming compression/decompression contract shared by
// the mandatory Text, Image, and Video engines as well as the shared Generic Binary capability.
type Engine interface {
	// Name returns the canonical identifier ("text", "image", "video", or "generic").
	Name() string

	// Supports reports whether this engine accepts ownership of the analyzed object.
	Supports(det detector.DetectionResult) bool

	// Candidates returns eligible lossless transformation specs for the analyzed object.
	Candidates(ctx context.Context, det detector.DetectionResult, origSize int64, requestedLevel string) ([]CandidateSpec, error)

	// Compress transforms raw original bytes from r into compressed representation bytes in w.
	Compress(ctx context.Context, spec CandidateSpec, r io.Reader, w io.Writer, budget ResourceBudget) (StageOutput, error)

	// Decompress executes the exact inverse transform from r into reconstructed original bytes in w.
	Decompress(ctx context.Context, codecName string, r io.Reader, w io.Writer, limits DecodeLimits) error
}
