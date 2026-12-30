package text

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"iris/internal/detector"
	"iris/internal/engines/contract"
	"iris/internal/manifest"
	"strings"
)

const EngineName = "text"

// Engine processes explicitly supported textual formats (TXT, JSON, CSV, XML, LOG)
// strictly as raw byte streams — never parsing, reserializing, or normalizing content.
type Engine struct {
	codecs *registry.Registry
}

// New creates a Text Processing Engine backed by the given codec registry.
func New(codecs *registry.Registry) *Engine {
	return &Engine{codecs: codecs}
}

// Name returns the canonical identifier of the Text Processing Engine.
func (e *Engine) Name() string {
	return EngineName
}

// Supports returns true if the detected format is an eligible text format.
func (e *Engine) Supports(det detector.DetectionResult) bool {
	if det.Outcome != "" && det.Outcome != detector.OutcomeSupportedCandidate {
		return false
	}
	if !det.TextEligible || det.PreCompressed {
		return false
	}
	switch det.Format {
	case "txt", "json", "csv", "xml", "log":
		return true
	default:
		return false
	}
}

// Candidates returns eligible lossless text transformation specs for the analyzed object.
func (e *Engine) Candidates(_ context.Context, det detector.DetectionResult, origSize int64, requestedLevel string) ([]contract.CandidateSpec, error) {
	if !e.Supports(det) || origSize <= 0 {
		return nil, nil
	}
	lvl := strings.TrimSpace(strings.ToLower(requestedLevel))
	if lvl == "" || lvl == "auto" {
		lvl = "default"
	}
	cands := []contract.CandidateSpec{
		{
			Engine:      EngineName,
			Codec:       "zstd",
			Level:       lvl,
			Priority:    65,
			Description: fmt.Sprintf("byte-exact text stream zstd (%s)", det.Format),
		},
	}
	if _, err := e.codecs.Get("gzip"); err == nil {
		cands = append(cands, contract.CandidateSpec{
			Engine:      EngineName,
			Codec:       "gzip",
			Level:       lvl,
			Priority:    30,
			Description: fmt.Sprintf("baseline deflate/gzip comparison (%s)", det.Format),
		})
	}
	return cands, nil
}

// Compress validates a bounded UTF-8 prefix strictly without mutating line endings, BOM, or whitespace,
// then encodes the untouched original byte stream using the selected codec (optionally dictionary-bound).
func (e *Engine) Compress(ctx context.Context, spec contract.CandidateSpec, r io.Reader, w io.Writer, _ contract.ResourceBudget) (contract.StageOutput, error) {
	br := bufio.NewReaderSize(r, 8192)
	prefix, err := br.Peek(8192)
	if err != nil && err != io.EOF && err != bufio.ErrBufferFull && len(prefix) == 0 {
		return contract.StageOutput{}, fmt.Errorf("text engine prefix peek: %w", err)
	}
	if !isValidTextBytes(prefix) {
		return contract.StageOutput{}, fmt.Errorf("text engine rejected non-UTF8 or binary control stream")
	}

	codecName := spec.Codec
	if codecName == "" {
		codecName = "zstd"
	}
	c, err := e.codecs.Get(codecName)
	if err != nil {
		return contract.StageOutput{}, fmt.Errorf("text engine codec lookup: %w", err)
	}

	if spec.DictionaryRef != nil && len(spec.DictionaryBytes) == 0 {
		return contract.StageOutput{}, fmt.Errorf("text engine missing dictionary bytes for referenced dict %q", spec.DictionaryRef.ID)
	}

	params, err := c.Compress(ctx, br, w, registry.CompressOptions{
		Level:      spec.Level,
		Dictionary: spec.DictionaryBytes,
	})
	if err != nil {
		return contract.StageOutput{}, err
	}

	var dictDeps []manifest.DictionaryDep
	if spec.DictionaryRef != nil {
		if params == nil {
			params = make(map[string]string)
		}
		params["dict_id"] = spec.DictionaryRef.ID
		params["dict_sha256"] = spec.DictionaryRef.SHA256
		dictDeps = []manifest.DictionaryDep{*spec.DictionaryRef}
	}

	return contract.StageOutput{
		Engine:              EngineName,
		TransformationID:    codecName + "-text-stream",
		Codec:               codecName,
		CodecVersion:        c.Version(),
		EncoderSettings:     params,
		OutputFormat:        codecName,
		DecoderRequirements: c.Version(),
		DictionaryDeps:      dictDeps,
	}, nil
}

// Decompress restores exact original text bytes using the named codec within safety limits.
func (e *Engine) Decompress(ctx context.Context, codecName string, r io.Reader, w io.Writer, limits contract.DecodeLimits) error {
	c, err := e.codecs.Get(codecName)
	if err != nil {
		return fmt.Errorf("text engine codec lookup: %w", err)
	}
	return c.Decompress(ctx, r, w, registry.Limits{
		MaxDecompressedBytes: limits.MaxDecompressedBytes,
		MaxDecoderWindow:     limits.MaxDecoderWindow,
		Dictionary:           limits.DictionaryBytes,
	})
}
