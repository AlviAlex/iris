package video

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"iris/internal/detector"
	"iris/internal/engines/contract"
	"strconv"
	"strings"
)

const EngineName = "video"

// Engine owns lossless reversible container and raw-video transformations for supported formats
// (AVI, MP4, MOV, MKV, Y4M). Path V1 performs bounded container partitioning (`v1-partition`);
// Path V2 handles trusted raw-video layouts (`v2-raw-zstd`, plus `ffmpeg`-gated FFV1/x265/x264).
type Engine struct {
	codecs *registry.Registry
	ffmpeg FFmpegToolPaths
}

// New creates a Video Processing Engine backed by the given codec registry and probes host ffmpeg tools.
func New(codecs *registry.Registry) *Engine {
	return &Engine{
		codecs: codecs,
		ffmpeg: ProbeFFmpegTools(),
	}
}

// NewWithFFmpeg creates a Video Engine with explicit FFmpeg binary tool paths.
func NewWithFFmpeg(codecs *registry.Registry, ffmpeg FFmpegToolPaths) *Engine {
	return &Engine{
		codecs: codecs,
		ffmpeg: ffmpeg,
	}
}

// Name returns the canonical identifier of the Video Processing Engine.
func (e *Engine) Name() string {
	return EngineName
}

// FFmpegAvailable reports whether host ffmpeg/ffprobe binaries were found for V2 FFV1/x265/x264 comparison.
func (e *Engine) FFmpegAvailable() bool {
	return e.ffmpeg.Available()
}

// Supports returns true if the analyzed object is an eligible video container or trusted raw-video format.
func (e *Engine) Supports(det detector.DetectionResult) bool {
	if det.Outcome != "" && det.Outcome != detector.OutcomeSupportedCandidate {
		return false
	}
	if det.Category != detector.CategoryVideo {
		return false
	}
	switch det.Format {
	case "avi", "mp4", "mov", "mkv", "y4m":
		return true
	default:
		return false
	}
}

// Candidates returns eligible lossless video transformation specs:
// - Y4M (self-describing raw video) exposes V2 raw layout transform (`v2-raw-zstd`, plus `ffmpeg` codecs if present).
// - MP4/MOV expose V1 reversible container partition (`v1-partition`) preserving `mdat` payloads untouched.
// - AVI exposes whole-container Zstd wrapper (`avi` raw streams) and V1 RIFF chunk partitioning.
func (e *Engine) Candidates(_ context.Context, det detector.DetectionResult, origSize int64, requestedLevel string) ([]contract.CandidateSpec, error) {
	if !e.Supports(det) || origSize <= 0 {
		return nil, nil
	}
	lvl := strings.TrimSpace(strings.ToLower(requestedLevel))

	switch det.Format {
	case "y4m":
		useLvl := lvl
		if useLvl == "" || useLvl == "auto" {
			useLvl = "default"
		}
		cands := []contract.CandidateSpec{
			{
				Engine:      EngineName,
				Codec:       CodecV2RawZstd,
				Level:       useLvl,
				Priority:    75,
				Description: "V2 trusted raw-video layout lossless transform (zstd pixel+sideinfo)",
			},
		}
		if e.ffmpeg.Available() {
			cands = append(cands,
				contract.CandidateSpec{Engine: EngineName, Codec: CodecV2RawFFV1, Priority: 72, Description: "V2 lossless FFV1 + verbatim sideinfo"},
				contract.CandidateSpec{Engine: EngineName, Codec: CodecV2RawX265, Priority: 68, Description: "V2 lossless x265 + verbatim sideinfo"},
			)
		}
		return cands, nil
	case "mp4", "mov":
		useLvl := lvl
		if useLvl == "" || useLvl == "auto" {
			useLvl = "default"
		}
		return []contract.CandidateSpec{
			{
				Engine:      EngineName,
				Codec:       CodecV1Partition,
				Level:       useLvl,
				Priority:    70,
				Description: fmt.Sprintf("V1 container byte-range partition (%s: metadata only, mdat opaque)", det.Format),
			},
		}, nil
	case "avi":
		useLvl := lvl
		if useLvl == "" || useLvl == "auto" {
			useLvl = "default"
		}
		return []contract.CandidateSpec{
			{
				Engine:      EngineName,
				Codec:       "zstd",
				Level:       useLvl,
				Priority:    55,
				Description: "byte-exact AVI whole-container zstd wrapper",
			},
			{
				Engine:      EngineName,
				Codec:       CodecV1Partition,
				Level:       useLvl,
				Priority:    50,
				Description: "V1 AVI RIFF chunk partition (hdrl/idx1/JUNK compressed, movi opaque)",
			},
		}, nil
	case "mkv":
		if det.PreCompressed && lvl == "" {
			return nil, nil
		}
		if lvl == "" || lvl == "auto" {
			lvl = "default"
		}
		return []contract.CandidateSpec{
			{
				Engine:      EngineName,
				Codec:       "zstd",
				Level:       lvl,
				Priority:    40,
				Description: "byte-exact MKV whole-container zstd wrapper",
			},
		}, nil
	default:
		return nil, nil
	}
}

// CompressRawWithLayout runs V2 lossless encoding using an explicit caller-supplied trusted RawVideoLayout
// (for packed/planar/strided headerless formats with pre-verified layout metadata).
func (e *Engine) CompressRawWithLayout(ctx context.Context, codecName string, raw []byte, layout RawVideoLayout, level string, w io.Writer) (contract.StageOutput, error) {
	framed, stage, err := CompressV2Raw(ctx, e.codecs, e.ffmpeg, codecName, raw, layout, level)
	if err != nil {
		return contract.StageOutput{}, err
	}
	if _, err := w.Write(framed.Bytes()); err != nil {
		return contract.StageOutput{}, err
	}
	return stage, nil
}

// Compress validates video container or trusted raw-video framing strictly without lossy transcoding.
func (e *Engine) Compress(ctx context.Context, spec contract.CandidateSpec, r io.Reader, w io.Writer, _ contract.ResourceBudget) (contract.StageOutput, error) {
	br := bufio.NewReaderSize(r, 8192)
	header, err := br.Peek(32)
	if err != nil && err != io.EOF && err != bufio.ErrBufferFull && len(header) == 0 {
		return contract.StageOutput{}, fmt.Errorf("video header peek: %w", err)
	}
	if err := validateVideoContainerHeader(header); err != nil {
		return contract.StageOutput{}, err
	}

	codecName := spec.Codec
	if codecName == "" {
		codecName = "zstd"
	}

	if isV2RawCodec(codecName) {
		raw, err := io.ReadAll(io.LimitReader(br, maxV2BufferedBytes+1))
		if err != nil {
			return contract.StageOutput{}, fmt.Errorf("read raw video stream for V2: %w", err)
		}
		if int64(len(raw)) > maxV2BufferedBytes {
			return contract.StageOutput{}, fmt.Errorf("raw video exceeds V2 buffered limit (%d bytes)", maxV2BufferedBytes)
		}
		if !bytes.HasPrefix(raw, []byte("YUV4MPEG2 ")) {
			return contract.StageOutput{}, ErrMissingRawLayout
		}
		layout, err := ParseY4MLayout(raw)
		if err != nil {
			return contract.StageOutput{}, err
		}
		return e.CompressRawWithLayout(ctx, codecName, raw, layout, spec.Level, w)
	}

	if codecName == CodecV1Partition {
		raw, err := io.ReadAll(io.LimitReader(br, maxV1BufferedBytes+1))
		if err != nil {
			return contract.StageOutput{}, fmt.Errorf("read video container for V1 partition: %w", err)
		}
		if int64(len(raw)) > maxV1BufferedBytes {
			return contract.StageOutput{}, fmt.Errorf("container exceeds V1 partition limit (%d bytes)", maxV1BufferedBytes)
		}

		var (
			containerFmt string
			spans        []PlannedSpan
		)
		switch {
		case len(raw) >= 12 && bytes.Equal(raw[:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("AVI ")):
			containerFmt = "avi"
			spans, err = ParseAVITopLevel(raw)
		case len(raw) >= 12 && bytes.Equal(raw[4:8], []byte("ftyp")):
			containerFmt = "mp4"
			if strings.HasPrefix(string(raw[8:12]), "qt") {
				containerFmt = "mov"
			}
			spans, err = ParseISOBMFFTopLevel(raw)
		default:
			return contract.StageOutput{}, fmt.Errorf("V1 partition unsupported for this video container layout")
		}
		if err != nil {
			return contract.StageOutput{}, err
		}

		lvl := spec.Level
		if lvl == "" || lvl == "auto" {
			lvl = "default"
		}
		framed, smap, err := CompressV1Partition(ctx, e.codecs, raw, containerFmt, spans, lvl)
		if err != nil {
			return contract.StageOutput{}, err
		}
		if _, err := w.Write(framed.Bytes()); err != nil {
			return contract.StageOutput{}, err
		}

		compressedCount := 0
		opaqueCount := 0
		for _, reg := range smap.Regions {
			if reg.CodecID == "none" {
				opaqueCount++
			} else {
				compressedCount++
			}
		}

		return contract.StageOutput{
			Engine:              EngineName,
			TransformationID:    CodecV1Partition,
			Codec:               CodecV1Partition,
			CodecVersion:        CodecV1Version,
			OutputFormat:        CodecV1Partition,
			DecoderRequirements: CodecV1Version,
			EncoderSettings: map[string]string{
				"container":          containerFmt,
				"level":              lvl,
				"partition_regions":  strconv.Itoa(len(smap.Regions)),
				"compressed_regions": strconv.Itoa(compressedCount),
				"opaque_regions":     strconv.Itoa(opaqueCount),
				"stored_payload":     strconv.FormatInt(smap.StoredPayloadBytes, 10),
			},
		}, nil
	}

	c, err := e.codecs.Get(codecName)
	if err != nil {
		return contract.StageOutput{}, fmt.Errorf("video engine codec lookup: %w", err)
	}
	params, err := c.Compress(ctx, br, w, registry.CompressOptions{Level: spec.Level})
	if err != nil {
		return contract.StageOutput{}, err
	}
	return contract.StageOutput{
		Engine:              EngineName,
		TransformationID:    codecName + "-video-wrapper",
		Codec:               codecName,
		CodecVersion:        c.Version(),
		EncoderSettings:     params,
		OutputFormat:        codecName,
		DecoderRequirements: c.Version(),
	}, nil
}

// Decompress restores exact original video bytes within strict decode limits.
func (e *Engine) Decompress(ctx context.Context, codecName string, r io.Reader, w io.Writer, limits contract.DecodeLimits) error {
	if codecName == CodecV1Partition {
		return DecompressV1Partition(ctx, e.codecs, r, w, limits)
	}
	if isV2RawCodec(codecName) {
		return DecompressV2Raw(ctx, e.codecs, e.ffmpeg, r, w, limits)
	}
	c, err := e.codecs.Get(codecName)
	if err != nil {
		return fmt.Errorf("video engine codec lookup: %w", err)
	}
	return c.Decompress(ctx, r, w, registry.Limits{
		MaxDecompressedBytes: limits.MaxDecompressedBytes,
		MaxDecoderWindow:     limits.MaxDecoderWindow,
	})
}

func isV2RawCodec(name string) bool {
	switch name {
	case CodecV2RawZstd, CodecV2RawFFV1, CodecV2RawX265, CodecV2RawX264:
		return true
	default:
		return false
	}
}

func validateVideoContainerHeader(header []byte) error {
	switch {
	case len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("AVI ")):
		return nil
	case len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")):
		boxSize := binary.BigEndian.Uint32(header[:4])
		if boxSize > 0 && boxSize < 12 {
			return fmt.Errorf("malformed ISO-BMFF container: invalid ftyp size %d", boxSize)
		}
		return nil
	case len(header) >= 4 && bytes.Equal(header[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}):
		return nil
	case len(header) >= 10 && bytes.Equal(header[:10], []byte("YUV4MPEG2 ")):
		return nil
	default:
		return fmt.Errorf("video engine rejected stream: unrecognized or truncated video container header")
	}
}
