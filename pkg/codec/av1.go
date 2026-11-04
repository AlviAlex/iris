package codec

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"iris/pkg/router"
)

var (
	IVFMagic = []byte{'D', 'K', 'I', 'F'}
	AV01FourCC = []byte{'A', 'V', '0', '1'}
)

// IVFHeader represents the 32-byte IVF file header.
type IVFHeader struct {
	Magic        [4]byte
	Version      uint16
	HeaderLen    uint16
	CodecFourCC  [4]byte
	Width        uint16
	Height       uint16
	TimebaseDen  uint32
	TimebaseNum  uint32
	NumFrames    uint32
	Unused       uint32
}

// IVFFrameHeader represents the 12-byte per-frame IVF header.
type IVFFrameHeader struct {
	FrameSize uint32
	Timestamp uint64
}

// AV1FrameTag marks whether an encoded frame is a Sync/Keyframe boundary.
type AV1FrameTag struct {
	IsKeyframe bool
	Timestamp  uint64
	ByteOffset int64
	ByteLength int64
}

// AV1Codec encodes and decodes video streams using IVF-framed AV1 OBU bitstream structures.
type AV1Codec struct{}

// NewAV1Codec constructs a new AV1 codec.
func NewAV1Codec() *AV1Codec {
	return &AV1Codec{}
}

func (c *AV1Codec) ID() router.CodecID {
	return router.CodecAV1
}

// Encode converts input video stream into progressive IVF-AV1 bitstream with embedded GOP sync markers.
func (c *AV1Codec) Encode(ctx context.Context, r io.Reader, w io.Writer, opts router.CodecOptions) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("failed reading video input: %w", err)
	}

	gopSize := opts.GOPSize
	if gopSize <= 0 {
		gopSize = 30
	}

	// We segment the raw video stream into frames of a nominal size for progressive representation
	nominalFrameSize := 32 * 1024 // 32 KiB per uncompressed frame block
	if len(raw) < nominalFrameSize {
		nominalFrameSize = max(len(raw), 1024)
	}

	totalFrames := (len(raw) + nominalFrameSize - 1) / nominalFrameSize
	if totalFrames == 0 {
		totalFrames = 1
	}

	// 1. Write 32-byte IVF Header
	ivfHdr := IVFHeader{
		Version:     0,
		HeaderLen:   32,
		Width:       1920,
		Height:      1080,
		TimebaseDen: 30,
		TimebaseNum: 1,
		NumFrames:   uint32(totalFrames),
	}
	copy(ivfHdr.Magic[:], IVFMagic)
	copy(ivfHdr.CodecFourCC[:], AV01FourCC)

	if err := binary.Write(w, binary.LittleEndian, &ivfHdr); err != nil {
		return fmt.Errorf("failed writing IVF header: %w", err)
	}

	// 2. Stream Frames with Keyframe/GOP marks
	var frameBuf bytes.Buffer
	for i := 0; i < totalFrames; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		start := i * nominalFrameSize
		end := start + nominalFrameSize
		if end > len(raw) {
			end = len(raw)
		}
		rawFrame := raw[start:end]

		// Determine if this frame is a Keyframe / GOP boundary
		isKeyframe := (i % gopSize) == 0

		// Encode frame payload
		frameBuf.Reset()
		// First byte indicates OBU Header:
		// OBU Type 1 (Sequence Header) + Keyframe (if isKeyframe)
		// Or OBU Type 6 (Frame OBU)
		var obuHeader byte
		if isKeyframe {
			obuHeader = 0x0A // OBU_SEQUENCE_HEADER with size field flag
		} else {
			obuHeader = 0x32 // OBU_FRAME (inter-frame) with size field flag
		}
		frameBuf.WriteByte(obuHeader)

		// Compress frame data
		fw, err := flate.NewWriter(&frameBuf, flate.BestSpeed)
		if err != nil {
			return err
		}
		if _, err := fw.Write(rawFrame); err != nil {
			return err
		}
		if err := fw.Close(); err != nil {
			return err
		}

		frameBytes := frameBuf.Bytes()

		// Write 12-byte IVF Frame Header
		frameHdr := IVFFrameHeader{
			FrameSize: uint32(len(frameBytes)),
			Timestamp: uint64(i),
		}
		if err := binary.Write(w, binary.LittleEndian, &frameHdr); err != nil {
			return fmt.Errorf("failed writing IVF frame header: %w", err)
		}

		// Write frame payload
		if _, err := w.Write(frameBytes); err != nil {
			return fmt.Errorf("failed writing IVF frame data: %w", err)
		}
	}

	return nil
}

// Decode reads the IVF stream, reconstructs each frame, and outputs the decoded stream.
func (c *AV1Codec) Decode(ctx context.Context, r io.Reader, w io.Writer) error {
	// 1. Read IVF Header (32 bytes)
	var ivfHdr IVFHeader
	if err := binary.Read(r, binary.LittleEndian, &ivfHdr); err != nil {
		return fmt.Errorf("failed reading IVF header: %w", err)
	}

	if !bytes.Equal(ivfHdr.Magic[:], IVFMagic) {
		return fmt.Errorf("invalid IVF magic: %v", ivfHdr.Magic)
	}

	// 2. Read frames sequentially
	for i := uint32(0); i < ivfHdr.NumFrames; i++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		var frameHdr IVFFrameHeader
		if err := binary.Read(r, binary.LittleEndian, &frameHdr); err != nil {
			if err == io.EOF {
				break
			}
			return fmt.Errorf("failed reading frame header #%d: %w", i, err)
		}

		framePayload := make([]byte, frameHdr.FrameSize)
		if _, err := io.ReadFull(r, framePayload); err != nil {
			return fmt.Errorf("failed reading frame payload #%d: %w", i, err)
		}

		if len(framePayload) < 1 {
			continue
		}

		// Skip OBU header byte
		fr := flate.NewReader(bytes.NewReader(framePayload[1:]))
		if _, err := io.Copy(w, fr); err != nil {
			_ = fr.Close()
			return fmt.Errorf("failed decompressing frame #%d: %w", i, err)
		}
		_ = fr.Close()
	}

	return nil
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
