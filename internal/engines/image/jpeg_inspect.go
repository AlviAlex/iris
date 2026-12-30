package image

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

const (
	maxJPEGInspectBytes    = 4 << 20 // Bounded JPEG structure inspection ceiling (4 MiB)
	maxJPEGInspectSegments = 4096
)

// JPEGVariantInfo captures structural traits discovered from bounded JPEG marker scanning.
type JPEGVariantInfo struct {
	Valid         bool   `json:"valid"`
	ErrorReason   string `json:"error_reason,omitempty"`
	Mode          string `json:"mode,omitempty"` // "baseline", "progressive", "other"
	Components    int    `json:"components,omitempty"`
	IsCMYKOrYCCK  bool   `json:"is_cmyk_or_ycck"`
	HasEXIF       bool   `json:"has_exif"`
	HasICC        bool   `json:"has_icc"`
	HasSOS        bool   `json:"has_sos"`
	HasEOI        bool   `json:"has_eoi"`
	UnusualOrder  bool   `json:"unusual_order"`
	JBRDEligible  bool   `json:"jbrd_eligible"`
}

// InspectJPEG performs bounded marker validation on a JPEG stream prefix or complete buffer.
// When requireEOI is true, truncated JPEGs missing trailing FF D9 fail validation cleanly.
func InspectJPEG(data []byte, requireEOI bool) JPEGVariantInfo {
	var info JPEGVariantInfo
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		info.ErrorReason = "missing JPEG SOI marker (FF D8)"
		return info
	}
	pos := 2
	seenSOF := false
	segments := 0

	for pos < len(data) && pos < maxJPEGInspectBytes {
		segments++
		if segments > maxJPEGInspectSegments {
			info.ErrorReason = "exceeded maximum bounded JPEG marker count"
			return info
		}

		// Scan fill 0xFF bytes conservatively
		if data[pos] != 0xFF {
			info.ErrorReason = fmt.Sprintf("expected JPEG marker byte 0xFF at offset %d, got 0x%02X", pos, data[pos])
			return info
		}
		for pos < len(data) && data[pos] == 0xFF {
			pos++
		}
		if pos >= len(data) {
			break
		}
		marker := data[pos]
		pos++

		// Standalone markers without length field
		if marker == 0x00 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		if marker == 0xD9 { // EOI
			info.HasEOI = true
			break
		}

		if pos+2 > len(data) {
			info.ErrorReason = fmt.Sprintf("truncated length for JPEG marker 0xFF%02X", marker)
			return info
		}
		segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(data) {
			if !requireEOI && marker != 0xDA {
				// Prefix-only buffer ended inside metadata segment; valid so far.
				info.Valid = true
				return info
			}
			info.ErrorReason = fmt.Sprintf("invalid or truncated JPEG segment 0xFF%02X (len=%d)", marker, segLen)
			return info
		}
		segPayload := data[pos+2 : pos+segLen]

		switch {
		case marker == 0xE1 && bytes.HasPrefix(segPayload, []byte("Exif\x00\x00")):
			info.HasEXIF = true
			if seenSOF {
				info.UnusualOrder = true
			}
		case marker == 0xE2 && bytes.HasPrefix(segPayload, []byte("ICC_PROFILE\x00")):
			info.HasICC = true
			if seenSOF {
				info.UnusualOrder = true
			}
		case marker == 0xC0: // SOF0 Baseline DCT
			seenSOF = true
			info.Mode = "baseline"
			if len(segPayload) >= 6 {
				info.Components = int(segPayload[5])
				info.IsCMYKOrYCCK = info.Components == 4
			}
		case marker == 0xC2: // SOF2 Progressive DCT
			seenSOF = true
			info.Mode = "progressive"
			if len(segPayload) >= 6 {
				info.Components = int(segPayload[5])
				info.IsCMYKOrYCCK = info.Components == 4
			}
		case marker == 0xC1 || marker == 0xC3 || (marker >= 0xC5 && marker <= 0xCF && marker != 0xCC):
			if marker != 0xC4 && marker != 0xC8 && marker != 0xCC {
				seenSOF = true
				info.Mode = "other"
				if len(segPayload) >= 6 {
					info.Components = int(segPayload[5])
					info.IsCMYKOrYCCK = info.Components == 4
				}
			}
		case marker == 0xDA: // SOS Start of Scan -> scan entropy payload for EOI
			info.HasSOS = true
			scanPos := pos + segLen
			for scanPos < len(data)-1 {
				if data[scanPos] == 0xFF {
					next := data[scanPos+1]
					if next == 0xD9 {
						info.HasEOI = true
						pos = scanPos + 2
						break
					}
					if next == 0x00 || (next >= 0xD0 && next <= 0xD7) || next == 0xFF {
						scanPos++
						continue
					}
				}
				scanPos++
			}
			if !info.HasEOI {
				pos = len(data)
			}
			goto doneScan
		}

		pos += segLen
	}

doneScan:
	if requireEOI {
		if !seenSOF {
			info.ErrorReason = "JPEG missing Start-Of-Frame (SOF) marker"
			return info
		}
		if !info.HasSOS {
			info.ErrorReason = "JPEG missing Start-Of-Scan (SOS) marker"
			return info
		}
		if !info.HasEOI {
			info.ErrorReason = "truncated JPEG: missing EOI (FF D9)"
			return info
		}
	}

	info.Valid = true
	// Standard Baseline (SOF0) and Progressive (SOF2) 1/3-component JPEGs in normal marker order
	// are primary JBRD evaluation candidates; CMYK/unusual markers require explicit validation before promotion.
	info.JBRDEligible = info.Valid && (info.Mode == "baseline" || info.Mode == "progressive") && !info.IsCMYKOrYCCK && !info.UnusualOrder
	return info
}

// validateImageHeader inspects bounded leading bytes for supported image formats without mutating streams.
func validateImageHeader(header []byte) error {
	switch {
	case len(header) >= 3 && header[0] == 0xFF && header[1] == 0xD8 && header[2] == 0xFF:
		info := InspectJPEG(header, false)
		if !info.Valid {
			return fmt.Errorf("malformed JPEG: %s", info.ErrorReason)
		}
		return nil
	case len(header) >= 8 && bytes.Equal(header[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}):
		if len(header) >= 16 && string(header[12:16]) != "IHDR" {
			return fmt.Errorf("malformed PNG: missing IHDR header chunk")
		}
		return nil
	case len(header) >= 4 && (bytes.Equal(header[:4], []byte{'I', 'I', '*', 0x00}) || bytes.Equal(header[:4], []byte{'M', 'M', 0x00, '*'})):
		if len(header) >= 8 {
			var ifdOffset uint32
			if header[0] == 'I' {
				ifdOffset = binary.LittleEndian.Uint32(header[4:8])
			} else {
				ifdOffset = binary.BigEndian.Uint32(header[4:8])
			}
			if ifdOffset < 8 {
				return fmt.Errorf("malformed TIFF: invalid first IFD offset %d", ifdOffset)
			}
		}
		return nil
	case len(header) >= 6 && (bytes.Equal(header[:6], []byte("GIF87a")) || bytes.Equal(header[:6], []byte("GIF89a"))):
		if len(header) > 6 && len(header) < 13 {
			return fmt.Errorf("truncated GIF logical screen descriptor")
		}
		return nil
	case len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WEBP")):
		if len(header) >= 16 {
			chunk := string(header[12:16])
			if chunk != "VP8 " && chunk != "VP8L" && chunk != "VP8X" {
				return fmt.Errorf("malformed WebP: unknown chunk %q", chunk)
			}
		}
		return nil
	case len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")) && (bytes.HasPrefix(header[8:12], []byte("avif")) || bytes.HasPrefix(header[8:12], []byte("avis"))):
		return nil
	default:
		return fmt.Errorf("image engine rejected stream: unrecognized or truncated image header")
	}
}

