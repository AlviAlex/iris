package video

import (
	"encoding/binary"
	"fmt"
)

const maxISOBMFFTopBoxes = 1024

// ParseISOBMFFTopLevel scans top-level MP4/MOV boxes cleanly with safe 64-bit arithmetic,
// strict nesting bounds (top-level only -> zero parent/child overlap), and opaque preservation
// of media (`mdat`) and unknown boxes. Trailing unparsed bytes are emitted as `unknown_opaque`.
func ParseISOBMFFTopLevel(data []byte) ([]PlannedSpan, error) {
	total := int64(len(data))
	if total < 12 {
		return nil, fmt.Errorf("ISO-BMFF stream too short (%d bytes)", total)
	}

	var spans []PlannedSpan
	var pos int64

	for boxCount := 0; pos < total; boxCount++ {
		if boxCount >= maxISOBMFFTopBoxes {
			// Cap parser iterations and preserve remainder safely as single opaque span.
			spans = append(spans, PlannedSpan{
				Class:  RegionOpaque,
				Tag:    "remainder",
				Offset: pos,
				Length: total - pos,
			})
			return spans, nil
		}
		if total-pos < 8 {
			spans = append(spans, PlannedSpan{
				Class:  RegionOpaque,
				Tag:    "trailing",
				Offset: pos,
				Length: total - pos,
			})
			return spans, nil
		}

		rawSize := uint64(binary.BigEndian.Uint32(data[pos : pos+4]))
		boxType := string(data[pos+4 : pos+8])

		var boxSize int64
		switch rawSize {
		case 0:
			// Size 0 means box extends to end of file per ISO/IEC 14496-12.
			boxSize = total - pos
		case 1:
			// Size 1 means 64-bit largesize immediately follows box type.
			if total-pos < 16 {
				return nil, fmt.Errorf("truncated 64-bit ISO-BMFF box %q at offset %d", boxType, pos)
			}
			extSize := binary.BigEndian.Uint64(data[pos+8 : pos+16])
			if extSize < 16 || extSize > uint64(total-pos) {
				return nil, fmt.Errorf("invalid 64-bit ISO-BMFF box %q size=%d at offset %d", boxType, extSize, pos)
			}
			boxSize = int64(extSize)
		default:
			if rawSize < 8 || rawSize > uint64(total-pos) {
				return nil, fmt.Errorf("invalid ISO-BMFF box %q size=%d at offset %d (remaining=%d)", boxType, rawSize, pos, total-pos)
			}
			boxSize = int64(rawSize)
		}

		class, compressible := classifyISOBMFFBox(boxType)
		spans = append(spans, PlannedSpan{
			Class:        class,
			Tag:          boxType,
			Offset:       pos,
			Length:       boxSize,
			Compressible: compressible,
		})
		pos += boxSize
	}

	return spans, nil
}

func classifyISOBMFFBox(boxType string) (RegionClass, bool) {
	switch boxType {
	case "ftyp":
		return RegionHeader, false
	case "mdat":
		// Encoded H.264/HEVC/AV1 payloads remain strictly opaque.
		return RegionMedia, false
	case "moov", "udta", "meta":
		return RegionMetadata, true
	case "free", "skip":
		return RegionPadding, true
	default:
		return RegionOpaque, false
	}
}

