package video

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"iris/internal/engines/contract"
	"sort"
	"strconv"
	"strings"
)

const (
	CodecV2RawZstd     = "v2-raw-zstd"
	CodecV2RawFFV1     = "v2-raw-ffv1"
	CodecV2RawX265     = "v2-raw-x265-lossless"
	CodecV2RawX264     = "v2-raw-x264-lossless"
	CodecV2Version     = "iris-v2-raw-1.0"
	v2EnvelopeMagic    = "IRISV2RW"
	maxV2HeaderLen     = 4 << 20
	maxV2BufferedBytes = 64 << 20
	maxRawDimension    = 16384
)

// ErrMissingRawLayout indicates headerless raw video cannot be transformed safely without trusted layout metadata.
var ErrMissingRawLayout = errors.New("raw video V2 requires trusted layout metadata (width, height, pixel_format, planes)")

// PlaneLayout describes one pixel plane inside each raw video frame.
type PlaneLayout struct {
	Name             string `json:"name"`
	Offset           int64  `json:"offset"` // Offset inside each frame (0..FrameStride)
	Stride           int64  `json:"stride"`
	RowCount         int64  `json:"row_count"`
	ValidBytesPerRow int64  `json:"valid_bytes_per_row"`
	PixelPacking     string `json:"pixel_packing"`
	BitDepth         int    `json:"bit_depth"`
	Endianness       string `json:"endianness"`
}

// RawVideoLayout defines trusted structural layout parameters needed to separate pixel samples
// from alignment padding, gaps, headers, and trailing bytes without loss.
type RawVideoLayout struct {
	Width        int           `json:"width"`
	Height       int           `json:"height"`
	PixelFormat  string        `json:"pixel_format"` // e.g. "yuv420p", "rgb24", "rgba"
	ChromaFormat string        `json:"chroma_format"`
	BitDepth     int           `json:"bit_depth"`
	Interlacing  string        `json:"interlacing"`
	FrameCount   int64         `json:"frame_count"`
	HeaderBytes  int64         `json:"header_bytes"` // File-level header bytes before frame 0
	FrameStride  int64         `json:"frame_stride"` // Total bytes occupied by one frame (planes + padding + frame gaps/headers)
	Planes       []PlaneLayout `json:"planes"`
}

type v2EnvelopeHeader struct {
	SchemaVersion  string         `json:"schema_version"`
	Layout         RawVideoLayout `json:"layout"`
	OriginalSize   int64          `json:"original_size"`
	OriginalSHA256 string         `json:"original_sha256"`
	PixelCodec     string         `json:"pixel_codec"`
	PixelCodecVer  string         `json:"pixel_codec_version"`
	PixelTightSize int64          `json:"pixel_tight_size"`
	PixelStoredLen int64          `json:"pixel_stored_len"`
	SideRawLen     int64          `json:"side_raw_len"`
	SideStoredLen  int64          `json:"side_stored_len"`
}

// ParseY4MLayout parses a strict ASCII YUV4MPEG2 (`y4m`) stream into a trusted RawVideoLayout
// covering file header, per-frame "FRAME...\n" headers, I420 planes, and any trailing bytes.
func ParseY4MLayout(raw []byte) (RawVideoLayout, error) {
	nlIdx := bytes.IndexByte(raw, '\n')
	if nlIdx < 0 || !bytes.HasPrefix(raw, []byte("YUV4MPEG2 ")) {
		return RawVideoLayout{}, fmt.Errorf("missing YUV4MPEG2 header line")
	}
	headerLine := string(raw[len("YUV4MPEG2 "):nlIdx])
	tokens := strings.Fields(headerLine)
	var width, height int
	chroma := "420"
	pixFmt := "yuv420p"
	bitDepth := 8
	interlacing := "progressive"

	for _, tok := range tokens {
		if len(tok) < 2 {
			continue
		}
		switch tok[0] {
		case 'W':
			w, err := strconv.Atoi(tok[1:])
			if err != nil || w <= 0 || w > maxRawDimension {
				return RawVideoLayout{}, fmt.Errorf("invalid Y4M width %q", tok)
			}
			width = w
		case 'H':
			h, err := strconv.Atoi(tok[1:])
			if err != nil || h <= 0 || h > maxRawDimension {
				return RawVideoLayout{}, fmt.Errorf("invalid Y4M height %q", tok)
			}
			height = h
		case 'C':
			chroma = tok[1:]
			if !strings.HasPrefix(chroma, "420") {
				return RawVideoLayout{}, fmt.Errorf("unsupported Y4M chroma %q (supported initial V2 profile: 420)", chroma)
			}
		case 'I':
			switch tok[1:] {
			case "p":
				interlacing = "progressive"
			case "t":
				interlacing = "interlaced-tff"
			case "b":
				interlacing = "interlaced-bff"
			}
		}
	}
	if width == 0 || height == 0 || width%2 != 0 || height%2 != 0 {
		return RawVideoLayout{}, fmt.Errorf("invalid Y4M 4:2:0 dimensions %dx%d", width, height)
	}

	headerBytes := int64(nlIdx + 1)
	if !bytes.HasPrefix(raw[headerBytes:], []byte("FRAME")) {
		return RawVideoLayout{}, fmt.Errorf("expected Y4M FRAME tag after header")
	}
	frameNL := bytes.IndexByte(raw[headerBytes:], '\n')
	if frameNL < 0 {
		return RawVideoLayout{}, fmt.Errorf("unterminated Y4M FRAME tag")
	}
	frameTagLen := int64(frameNL + 1)
	yPlaneSize := int64(width) * int64(height)
	uvPlaneSize := int64(width/2) * int64(height/2)
	frameStride := frameTagLen + yPlaneSize + uvPlaneSize*2
	if headerBytes+frameStride > int64(len(raw)) {
		return RawVideoLayout{}, fmt.Errorf("truncated Y4M frame 0")
	}

	frameCount := (int64(len(raw)) - headerBytes) / frameStride
	if frameCount <= 0 {
		return RawVideoLayout{}, fmt.Errorf("no complete Y4M frames found")
	}

	return RawVideoLayout{
		Width:        width,
		Height:       height,
		PixelFormat:  pixFmt,
		ChromaFormat: "4:2:0",
		BitDepth:     bitDepth,
		Interlacing:  interlacing,
		FrameCount:   frameCount,
		HeaderBytes:  headerBytes,
		FrameStride:  frameStride,
		Planes: []PlaneLayout{
			{
				Name:             "Y",
				Offset:           frameTagLen,
				Stride:           int64(width),
				RowCount:         int64(height),
				ValidBytesPerRow: int64(width),
				PixelPacking:     "planar-8bit",
				BitDepth:         8,
				Endianness:       "none",
			},
			{
				Name:             "U",
				Offset:           frameTagLen + yPlaneSize,
				Stride:           int64(width / 2),
				RowCount:         int64(height / 2),
				ValidBytesPerRow: int64(width / 2),
				PixelPacking:     "planar-8bit",
				BitDepth:         8,
				Endianness:       "none",
			},
			{
				Name:             "V",
				Offset:           frameTagLen + yPlaneSize + uvPlaneSize,
				Stride:           int64(width / 2),
				RowCount:         int64(height / 2),
				ValidBytesPerRow: int64(width / 2),
				PixelPacking:     "planar-8bit",
				BitDepth:         8,
				Endianness:       "none",
			},
		},
	}, nil
}

// ValidateRawLayout enforces strict bounds, non-overlapping planes, and overflow-safe sizing.
func ValidateRawLayout(origSize int64, l RawVideoLayout) error {
	if l.Width <= 0 || l.Height <= 0 || l.Width > maxRawDimension || l.Height > maxRawDimension {
		return fmt.Errorf("invalid raw dimensions %dx%d", l.Width, l.Height)
	}
	if l.PixelFormat == "" || len(l.Planes) == 0 {
		return ErrMissingRawLayout
	}
	if l.FrameCount <= 0 || l.HeaderBytes < 0 || l.FrameStride <= 0 {
		return fmt.Errorf("invalid frame_count=%d header_bytes=%d frame_stride=%d", l.FrameCount, l.HeaderBytes, l.FrameStride)
	}
	// Overflow-safe check for HeaderBytes + FrameCount * FrameStride <= origSize
	if l.FrameStride > (origSize-l.HeaderBytes)/l.FrameCount {
		return fmt.Errorf("layout frame spans exceed original size (%d bytes)", origSize)
	}

	sorted := append([]PlaneLayout(nil), l.Planes...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Offset < sorted[j].Offset })

	var prevEnd int64
	for i, p := range sorted {
		if p.Offset < 0 || p.RowCount <= 0 || p.ValidBytesPerRow <= 0 || p.Stride < p.ValidBytesPerRow {
			return fmt.Errorf("invalid plane %q parameters", p.Name)
		}
		if p.Stride > (l.FrameStride-p.Offset)/p.RowCount {
			return fmt.Errorf("plane %q rows exceed frame_stride (%d)", p.Name, l.FrameStride)
		}
		if i > 0 && p.Offset < prevEnd {
			return fmt.Errorf("overlapping planes inside frame at plane %q (offset=%d < prevEnd=%d)", p.Name, p.Offset, prevEnd)
		}
		prevEnd = p.Offset + p.RowCount*p.Stride
	}
	return nil
}

// extractPixelAndSideStreams splits raw into:
// 1. tightPixels: tightly packed valid pixel bytes across all frames & planes.
// 2. sideInfo: EVERY remaining byte in exact sequential order (headers, inter-plane gaps, row padding dirt, trailing bytes).
func extractPixelAndSideStreams(raw []byte, l RawVideoLayout) ([]byte, []byte, error) {
	if err := ValidateRawLayout(int64(len(raw)), l); err != nil {
		return nil, nil, err
	}

	sorted := append([]PlaneLayout(nil), l.Planes...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Offset < sorted[j].Offset })

	var pixels bytes.Buffer
	var side bytes.Buffer

	// Lead header bytes
	if l.HeaderBytes > 0 {
		side.Write(raw[:l.HeaderBytes])
	}

	frameBase := l.HeaderBytes
	for f := int64(0); f < l.FrameCount; f++ {
		cursor := frameBase
		for _, p := range sorted {
			planeStart := frameBase + p.Offset
			if planeStart > cursor {
				// Inter-plane / frame preamble gap preserved verbatim
				side.Write(raw[cursor:planeStart])
			}
			rowPos := planeStart
			for r := int64(0); r < p.RowCount; r++ {
				pixels.Write(raw[rowPos : rowPos+p.ValidBytesPerRow])
				if p.Stride > p.ValidBytesPerRow {
					// Dirty/alignment row padding preserved verbatim
					side.Write(raw[rowPos+p.ValidBytesPerRow : rowPos+p.Stride])
				}
				rowPos += p.Stride
			}
			cursor = rowPos
		}
		frameEnd := frameBase + l.FrameStride
		if frameEnd > cursor {
			// Trailing per-frame gap preserved verbatim
			side.Write(raw[cursor:frameEnd])
		}
		frameBase = frameEnd
	}

	// File trailing bytes after final frame
	if int64(len(raw)) > frameBase {
		side.Write(raw[frameBase:])
	}

	return pixels.Bytes(), side.Bytes(), nil
}

// reassembleFromPixelAndSide restores the EXACT original bytes from tightPixels and sideInfo under RawVideoLayout.
func reassembleFromPixelAndSide(tightPixels, sideInfo []byte, l RawVideoLayout, origSize int64) ([]byte, error) {
	if err := ValidateRawLayout(origSize, l); err != nil {
		return nil, err
	}
	sorted := append([]PlaneLayout(nil), l.Planes...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Offset < sorted[j].Offset })

	out := make([]byte, 0, origSize)
	pixOff := 0
	sideOff := 0

	takeSide := func(n int) ([]byte, error) {
		if sideOff+n > len(sideInfo) {
			return nil, fmt.Errorf("side-info stream underflow: need %d bytes at %d (len=%d)", n, sideOff, len(sideInfo))
		}
		s := sideInfo[sideOff : sideOff+n]
		sideOff += n
		return s, nil
	}
	takePix := func(n int) ([]byte, error) {
		if pixOff+n > len(tightPixels) {
			return nil, fmt.Errorf("pixel stream underflow: need %d bytes at %d (len=%d)", n, pixOff, len(tightPixels))
		}
		s := tightPixels[pixOff : pixOff+n]
		pixOff += n
		return s, nil
	}

	if l.HeaderBytes > 0 {
		h, err := takeSide(int(l.HeaderBytes))
		if err != nil {
			return nil, err
		}
		out = append(out, h...)
	}

	var framePosInOrig int64 = l.HeaderBytes
	for f := int64(0); f < l.FrameCount; f++ {
		cursor := int64(0)
		for _, p := range sorted {
			if p.Offset > cursor {
				gap, err := takeSide(int(p.Offset - cursor))
				if err != nil {
					return nil, err
				}
				out = append(out, gap...)
			}
			for r := int64(0); r < p.RowCount; r++ {
				rowPix, err := takePix(int(p.ValidBytesPerRow))
				if err != nil {
					return nil, err
				}
				out = append(out, rowPix...)
				if p.Stride > p.ValidBytesPerRow {
					pad, err := takeSide(int(p.Stride - p.ValidBytesPerRow))
					if err != nil {
						return nil, err
					}
					out = append(out, pad...)
				}
			}
			cursor = p.Offset + p.RowCount*p.Stride
		}
		if l.FrameStride > cursor {
			tailFrame, err := takeSide(int(l.FrameStride - cursor))
			if err != nil {
				return nil, err
			}
			out = append(out, tailFrame...)
		}
		framePosInOrig += l.FrameStride
	}

	if origSize > framePosInOrig {
		trailing, err := takeSide(int(origSize - framePosInOrig))
		if err != nil {
			return nil, err
		}
		out = append(out, trailing...)
	}

	if pixOff != len(tightPixels) || sideOff != len(sideInfo) {
		return nil, fmt.Errorf("v2 stream consumption mismatch: pix=%d/%d side=%d/%d", pixOff, len(tightPixels), sideOff, len(sideInfo))
	}
	return out, nil
}

// CompressV2Raw encodes a validated raw-video buffer + trusted layout using Zstd or an FFmpeg lossless
// pixel codec plus Zstd-compressed verbatim side information inside a self-framing IRISV2RW envelope.
func CompressV2Raw(
	ctx context.Context,
	codecs *registry.Registry,
	ffmpeg FFmpegToolPaths,
	codecName string,
	raw []byte,
	layout RawVideoLayout,
	level string,
) (bytes.Buffer, contract.StageOutput, error) {
	var out bytes.Buffer
	tightPixels, sideInfo, err := extractPixelAndSideStreams(raw, layout)
	if err != nil {
		return out, contract.StageOutput{}, err
	}

	zstdImpl, err := codecs.Get("zstd")
	if err != nil {
		return out, contract.StageOutput{}, fmt.Errorf("zstd codec required for V2 side-info: %w", err)
	}

	var sideComp bytes.Buffer
	if len(sideInfo) > 0 {
		if _, err := zstdImpl.Compress(ctx, bytes.NewReader(sideInfo), &sideComp, registry.CompressOptions{Level: "default"}); err != nil {
			return out, contract.StageOutput{}, fmt.Errorf("compress V2 side-info: %w", err)
		}
	}

	var pixComp bytes.Buffer
	pixVer := zstdImpl.Version()
	if codecName == CodecV2RawZstd || codecName == "" {
		codecName = CodecV2RawZstd
		if _, err := zstdImpl.Compress(ctx, bytes.NewReader(tightPixels), &pixComp, registry.CompressOptions{Level: level}); err != nil {
			return out, contract.StageOutput{}, fmt.Errorf("compress V2 tight pixels: %w", err)
		}
	} else {
		encoded, ver, err := ffmpeg.CompressRawWithFFmpeg(ctx, codecName, layout, tightPixels)
		if err != nil {
			return out, contract.StageOutput{}, err
		}
		pixComp.Write(encoded)
		pixVer = ver
	}

	origSum := sha256.Sum256(raw)
	hdr := v2EnvelopeHeader{
		SchemaVersion:  "1.0",
		Layout:         layout,
		OriginalSize:   int64(len(raw)),
		OriginalSHA256: hex.EncodeToString(origSum[:]),
		PixelCodec:     codecName,
		PixelCodecVer:  pixVer,
		PixelTightSize: int64(len(tightPixels)),
		PixelStoredLen: int64(pixComp.Len()),
		SideRawLen:     int64(len(sideInfo)),
		SideStoredLen:  int64(sideComp.Len()),
	}
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return out, contract.StageOutput{}, err
	}

	out.WriteString(v2EnvelopeMagic)
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(hdrJSON)))
	out.Write(lenBuf[:])
	out.Write(hdrJSON)
	out.Write(sideComp.Bytes())
	out.Write(pixComp.Bytes())

	return out, contract.StageOutput{
		Engine:              EngineName,
		TransformationID:    codecName,
		Codec:               codecName,
		CodecVersion:        CodecV2Version + "+" + pixVer,
		OutputFormat:        codecName,
		DecoderRequirements: CodecV2Version + "+" + pixVer,
		EncoderSettings: map[string]string{
			"pixel_format":   layout.PixelFormat,
			"dimensions":     fmt.Sprintf("%dx%d", layout.Width, layout.Height),
			"frames":         strconv.FormatInt(layout.FrameCount, 10),
			"pixel_tight":    strconv.Itoa(len(tightPixels)),
			"side_raw_bytes": strconv.Itoa(len(sideInfo)),
		},
	}, nil
}

// DecompressV2Raw restores the exact original raw-video layout (pixels + dirty padding + gaps + trailing bytes)
// and verifies SHA-256 against the embedded and decoded original digest.
func DecompressV2Raw(
	ctx context.Context,
	codecs *registry.Registry,
	ffmpeg FFmpegToolPaths,
	r io.Reader,
	w io.Writer,
	limits contract.DecodeLimits,
) error {
	var magicAndLen [12]byte
	if _, err := io.ReadFull(r, magicAndLen[:]); err != nil {
		return fmt.Errorf("read V2 header prefix: %w", err)
	}
	if string(magicAndLen[:8]) != v2EnvelopeMagic {
		return fmt.Errorf("invalid V2 raw magic %q", string(magicAndLen[:8]))
	}
	hdrLen := binary.BigEndian.Uint32(magicAndLen[8:12])
	if hdrLen == 0 || hdrLen > maxV2HeaderLen {
		return fmt.Errorf("invalid V2 header length %d", hdrLen)
	}
	hdrJSON := make([]byte, hdrLen)
	if _, err := io.ReadFull(r, hdrJSON); err != nil {
		return fmt.Errorf("read V2 header body: %w", err)
	}
	var hdr v2EnvelopeHeader
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil {
		return fmt.Errorf("parse V2 header: %w", err)
	}
	if limits.MaxDecompressedBytes > 0 && hdr.OriginalSize > limits.MaxDecompressedBytes {
		return fmt.Errorf("V2 original_size (%d) exceeds decode limit (%d)", hdr.OriginalSize, limits.MaxDecompressedBytes)
	}
	if err := ValidateRawLayout(hdr.OriginalSize, hdr.Layout); err != nil {
		return err
	}

	zstdImpl, err := codecs.Get("zstd")
	if err != nil {
		return err
	}

	var sideInfo []byte
	if hdr.SideStoredLen > 0 {
		sideStored := make([]byte, hdr.SideStoredLen)
		if _, err := io.ReadFull(r, sideStored); err != nil {
			return fmt.Errorf("read V2 compressed side-info: %w", err)
		}
		var sideOut bytes.Buffer
		if err := zstdImpl.Decompress(ctx, bytes.NewReader(sideStored), &sideOut, registry.Limits{
			MaxDecompressedBytes: hdr.SideRawLen,
			MaxDecoderWindow:     limits.MaxDecoderWindow,
		}); err != nil {
			return fmt.Errorf("decompress V2 side-info: %w", err)
		}
		sideInfo = sideOut.Bytes()
	}

	pixStored := make([]byte, hdr.PixelStoredLen)
	if _, err := io.ReadFull(r, pixStored); err != nil {
		return fmt.Errorf("read V2 pixel stream: %w", err)
	}

	var tightPixels []byte
	if hdr.PixelCodec == CodecV2RawZstd || hdr.PixelCodec == "" {
		var pixOut bytes.Buffer
		if err := zstdImpl.Decompress(ctx, bytes.NewReader(pixStored), &pixOut, registry.Limits{
			MaxDecompressedBytes: hdr.PixelTightSize,
			MaxDecoderWindow:     limits.MaxDecoderWindow,
		}); err != nil {
			return fmt.Errorf("decompress V2 pixels (zstd): %w", err)
		}
		tightPixels = pixOut.Bytes()
	} else {
		decPix, err := ffmpeg.DecompressRawWithFFmpeg(ctx, hdr.PixelCodec, hdr.Layout, pixStored, hdr.PixelTightSize)
		if err != nil {
			return err
		}
		tightPixels = decPix
	}

	reconstructed, err := reassembleFromPixelAndSide(tightPixels, sideInfo, hdr.Layout, hdr.OriginalSize)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(reconstructed)
	if hdr.OriginalSHA256 != "" && hex.EncodeToString(sum[:]) != hdr.OriginalSHA256 {
		return fmt.Errorf("V2 reconstructed raw-video SHA-256 mismatch")
	}

	_, err = w.Write(reconstructed)
	return err
}

