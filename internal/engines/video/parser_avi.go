package video

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

const maxAVITopChunks = 4096

// ParseAVITopLevel scans top-level RIFF AVI chunks safely without descending inside `movi`,
// preventing parent/child overlap while marking `hdrl`/`idx1`/`JUNK` compressible and `movi`/unknown opaque.
func ParseAVITopLevel(data []byte) ([]PlannedSpan, error) {
	total := int64(len(data))
	if total < 12 || !bytes.Equal(data[:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("AVI ")) {
		return nil, fmt.Errorf("not a valid RIFF AVI header")
	}

	spans := []PlannedSpan{
		{
			Class:        RegionHeader,
			Tag:          "RIFF",
			Offset:       0,
			Length:       12,
			Compressible: false,
		},
	}

	var pos int64 = 12
	for chunkCount := 0; pos < total; chunkCount++ {
		if chunkCount >= maxAVITopChunks || total-pos < 8 {
			spans = append(spans, PlannedSpan{
				Class:  RegionOpaque,
				Tag:    "trailing",
				Offset: pos,
				Length: total - pos,
			})
			return spans, nil
		}

		tag := string(data[pos : pos+4])
		payloadLen := uint64(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		// RIFF chunks are word-aligned (2-byte aligned); safe arithmetic bounds check.
		paddedPayload := payloadLen + (payloadLen & 1)
		spanLen := int64(8) + int64(paddedPayload)
		if paddedPayload > uint64(total-pos-8) {
			// Fallback conservatively if truncated/over-declared chunk size: clamp rest as opaque.
			spans = append(spans, PlannedSpan{
				Class:  RegionOpaque,
				Tag:    tag,
				Offset: pos,
				Length: total - pos,
			})
			return spans, nil
		}

		class := RegionOpaque
		compressible := false
		resolvedTag := tag

		switch tag {
		case "LIST":
			if total-pos >= 12 {
				listForm := string(data[pos+8 : pos+12])
				resolvedTag = "LIST:" + listForm
				switch listForm {
				case "hdrl", "INFO":
					class = RegionMetadata
					compressible = true
				case "movi":
					class = RegionMedia
					compressible = false
				}
			}
		case "idx1":
			class = RegionIndex
			compressible = true
		case "JUNK":
			class = RegionPadding
			compressible = true
		}

		spans = append(spans, PlannedSpan{
			Class:        class,
			Tag:          resolvedTag,
			Offset:       pos,
			Length:       spanLen,
			Compressible: compressible,
		})
		pos += spanLen
	}

	return spans, nil
}

