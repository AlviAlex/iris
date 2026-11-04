package chunker

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"iris/pkg/codec"
)

// MediaBoundaryChunker segments AV1 video bitstreams along GOP (Group of Pictures)
// and Keyframe boundaries to ensure independent decodability and version-level reuse.
type MediaBoundaryChunker struct {
	targetChunkSize int
}

// NewMediaBoundaryChunker creates a new boundary-aware video chunker.
func NewMediaBoundaryChunker(targetChunkSize int) *MediaBoundaryChunker {
	return &MediaBoundaryChunker{
		targetChunkSize: targetChunkSize,
	}
}

// ChunkStream parses the IVF/AV1 bitstream on the fly, splitting at keyframe GOP boundaries.
func (c *MediaBoundaryChunker) ChunkStream(ctx context.Context, r io.Reader) (<-chan *Chunk, <-chan error) {
	out := make(chan *Chunk, 16)
	errCh := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errCh)

		// 1. Read IVF Header (32 bytes)
		var ivfHdr codec.IVFHeader
		if err := binary.Read(r, binary.LittleEndian, &ivfHdr); err != nil {
			errCh <- fmt.Errorf("failed reading IVF header: %w", err)
			return
		}

		var currentChunkBuf bytes.Buffer
		// Prepend IVF header into the first chunk, or ensure chunks maintain boundary framing
		_ = binary.Write(&currentChunkBuf, binary.LittleEndian, &ivfHdr)

		var currentOffset int64
		chunkIdx := 0
		frameCountInChunk := 0
		var startTimestamp uint64
		var endTimestamp uint64
		firstFrameInChunk := true

		flushChunk := func() error {
			if currentChunkBuf.Len() == 0 {
				return nil
			}

			chunkData := make([]byte, currentChunkBuf.Len())
			copy(chunkData, currentChunkBuf.Bytes())

			chunk := &Chunk{
				ID:             CalculateChunkID(chunkData),
				Index:          chunkIdx,
				Offset:         currentOffset,
				Size:           int64(len(chunkData)),
				Data:           chunkData,
				IsSyncBoundary: true, // Segmented strictly at keyframe/GOP boundary!
				Checksum:       CalculateChecksum(chunkData),
				Metadata: map[string]string{
					"start_timestamp": fmt.Sprintf("%d", startTimestamp),
					"end_timestamp":   fmt.Sprintf("%d", endTimestamp),
					"frame_count":     fmt.Sprintf("%d", frameCountInChunk),
					"codec":           "AV1",
					"is_keyframe_gop": "true",
				},
			}

			select {
			case out <- chunk:
			case <-ctx.Done():
				return ctx.Err()
			}

			currentOffset += int64(len(chunkData))
			chunkIdx++
			currentChunkBuf.Reset()
			frameCountInChunk = 0
			firstFrameInChunk = true
			return nil
		}

		for i := uint32(0); i < ivfHdr.NumFrames; i++ {
			select {
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			default:
			}

			var frameHdr codec.IVFFrameHeader
			if err := binary.Read(r, binary.LittleEndian, &frameHdr); err != nil {
				if err == io.EOF {
					break
				}
				errCh <- fmt.Errorf("error reading frame header: %w", err)
				return
			}

			framePayload := make([]byte, frameHdr.FrameSize)
			if _, err := io.ReadFull(r, framePayload); err != nil {
				errCh <- fmt.Errorf("error reading frame payload: %w", err)
				return
			}

			// Check if this frame is a Keyframe / GOP Start
			// In our AV1 codec, Sequence Header OBU = 0x0A marks the GOP Keyframe start
			isKeyframe := len(framePayload) > 0 && (framePayload[0] == 0x0A)

			// If we hit a new GOP boundary and the chunk has accumulated sufficient bytes, flush!
			if isKeyframe && !firstFrameInChunk && currentChunkBuf.Len() >= c.targetChunkSize {
				if err := flushChunk(); err != nil {
					errCh <- err
					return
				}
			}

			if firstFrameInChunk {
				startTimestamp = frameHdr.Timestamp
				firstFrameInChunk = false
			}
			endTimestamp = frameHdr.Timestamp
			frameCountInChunk++

			// Append frame to current chunk buffer
			_ = binary.Write(&currentChunkBuf, binary.LittleEndian, &frameHdr)
			currentChunkBuf.Write(framePayload)
		}

		// Flush any remaining frames
		if currentChunkBuf.Len() > 0 {
			if err := flushChunk(); err != nil {
				errCh <- err
				return
			}
		}

		errCh <- nil
	}()

	return out, errCh
}
