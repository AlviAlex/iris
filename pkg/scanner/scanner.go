package scanner

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
)

// MediaType categorizes the detected format into broad classes for routing.
type MediaType string

const (
	MediaTypeImage      MediaType = "image"
	MediaTypeVideo      MediaType = "video"
	MediaTypeStructured MediaType = "structured"
	MediaTypeBinary     MediaType = "binary"
	MediaTypeUnknown    MediaType = "unknown"
)

// FileMetadata holds the inspected properties of an incoming file.
type FileMetadata struct {
	MIMEType    string            `json:"mime_type"`
	Format      string            `json:"format"`
	MediaType   MediaType         `json:"media_type"`
	Size        int64             `json:"size,omitempty"`
	Signature   string            `json:"signature"`
	Attributes  map[string]string `json:"attributes,omitempty"`
}

// Scanner inspects initial byte signatures and metadata without consuming the full stream.
type Scanner struct {
	sniffBufferSize int
}

// NewScanner creates a new file scanner with a default sniff buffer size.
func NewScanner() *Scanner {
	return &Scanner{
		sniffBufferSize: 4096,
	}
}

// Scan reads initial bytes from reader, identifies the format, and returns the metadata
// along with a reconstructed reader so downstream stages can read the full stream from byte 0.
func (s *Scanner) Scan(r io.Reader) (*FileMetadata, io.Reader, error) {
	br := bufio.NewReaderSize(r, s.sniffBufferSize)
	header, err := br.Peek(s.sniffBufferSize)
	if err != nil && err != io.EOF && len(header) == 0 {
		return nil, nil, fmt.Errorf("failed to peek stream signature: %w", err)
	}

	meta := s.detect(header)
	return meta, br, nil
}

// detect inspects magic numbers and byte signatures.
func (s *Scanner) detect(header []byte) *FileMetadata {
	meta := &FileMetadata{
		MIMEType:   "application/octet-stream",
		Format:     "binary",
		MediaType:  MediaTypeBinary,
		Attributes: make(map[string]string),
	}

	if len(header) == 0 {
		return meta
	}

	// Capture hex signature of the first 8 bytes for traceability
	sigLen := min(len(header), 8)
	meta.Signature = fmt.Sprintf("%02X", header[:sigLen])

	// 1. AV1 IVF Bitstream Signature: "DKIF" (0x44 0x4B 0x49 0x46)
	if len(header) >= 4 && bytes.Equal(header[:4], []byte("DKIF")) {
		meta.MIMEType = "video/x-ivf"
		meta.Format = "ivf-av1"
		meta.MediaType = MediaTypeVideo
		if len(header) >= 32 {
			width := binary.LittleEndian.Uint16(header[12:14])
			height := binary.LittleEndian.Uint16(header[14:16])
			fourcc := string(header[8:12])
			meta.Attributes["width"] = fmt.Sprintf("%d", width)
			meta.Attributes["height"] = fmt.Sprintf("%d", height)
			meta.Attributes["fourcc"] = fourcc
		}
		return meta
	}

	// 2. MP4 / ISOBMFF / AVIF (ftyp box)
	if len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")) {
		brand := string(header[8:12])
		meta.Attributes["brand"] = brand

		switch {
		case strings.HasPrefix(brand, "avif") || strings.HasPrefix(brand, "avis"):
			meta.MIMEType = "image/avif"
			meta.Format = "avif"
			meta.MediaType = MediaTypeImage
		case strings.HasPrefix(brand, "isom"), strings.HasPrefix(brand, "mp4"), strings.HasPrefix(brand, "iso2"):
			meta.MIMEType = "video/mp4"
			meta.Format = "mp4"
			meta.MediaType = MediaTypeVideo
		default:
			meta.MIMEType = "video/quicktime"
			meta.Format = "mov"
			meta.MediaType = MediaTypeVideo
		}
		return meta
	}

	// 3. Matroska / WebM: EBML header 0x1A 0x45 0xDF 0xA3
	if len(header) >= 4 && bytes.Equal(header[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}) {
		meta.MIMEType = "video/webm"
		meta.Format = "webm"
		meta.MediaType = MediaTypeVideo
		return meta
	}

	// 4. PNG: 0x89 'P' 'N' 'G' 0x0D 0x0A 0x1A 0x0A
	if len(header) >= 8 && bytes.Equal(header[:8], []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}) {
		meta.MIMEType = "image/png"
		meta.Format = "png"
		meta.MediaType = MediaTypeImage
		if len(header) >= 24 {
			width := binary.BigEndian.Uint32(header[16:20])
			height := binary.BigEndian.Uint32(header[20:24])
			meta.Attributes["width"] = fmt.Sprintf("%d", width)
			meta.Attributes["height"] = fmt.Sprintf("%d", height)
		}
		return meta
	}

	// 5. JPEG: 0xFF 0xD8 0xFF
	if len(header) >= 3 && header[0] == 0xFF && header[1] == 0xD8 && header[2] == 0xFF {
		meta.MIMEType = "image/jpeg"
		meta.Format = "jpeg"
		meta.MediaType = MediaTypeImage
		return meta
	}

	// 6. GIF: "GIF87a" or "GIF89a"
	if len(header) >= 6 && (bytes.Equal(header[:6], []byte("GIF87a")) || bytes.Equal(header[:6], []byte("GIF89a"))) {
		meta.MIMEType = "image/gif"
		meta.Format = "gif"
		meta.MediaType = MediaTypeImage
		return meta
	}

	// 7. WebP / RIFF: "RIFF" .... "WEBP"
	if len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WEBP")) {
		meta.MIMEType = "image/webp"
		meta.Format = "webp"
		meta.MediaType = MediaTypeImage
		return meta
	}

	// 8. PDF Document: "%PDF-" (pre-compressed container)
	if len(header) >= 5 && bytes.Equal(header[:5], []byte("%PDF-")) {
		meta.MIMEType = "application/pdf"
		meta.Format = "pdf"
		meta.MediaType = MediaTypeStructured
		meta.Attributes["pre_compressed"] = "true"
		meta.Attributes["note"] = "PDF streams are internally pre-compressed"
		return meta
	}

	// 9. ZIP Archive: 'P' 'K' 0x03 0x04
	if len(header) >= 4 && bytes.Equal(header[:4], []byte{0x50, 0x4B, 0x03, 0x04}) {
		meta.MIMEType = "application/zip"
		meta.Format = "zip"
		meta.MediaType = MediaTypeBinary
		meta.Attributes["pre_compressed"] = "true"
		return meta
	}

	// 10. GZIP Archive: 0x1F 0x8B
	if len(header) >= 2 && header[0] == 0x1F && header[1] == 0x8B {
		meta.MIMEType = "application/gzip"
		meta.Format = "gzip"
		meta.MediaType = MediaTypeBinary
		meta.Attributes["pre_compressed"] = "true"
		return meta
	}

	// 11. Structured Data: JSON (starts with '{' or '[')
	trimmed := bytes.TrimSpace(header)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		meta.MIMEType = "application/json"
		meta.Format = "json"
		meta.MediaType = MediaTypeStructured
		return meta
	}

	// 9. Structured Data: CSV / TSV / Tabular (text with delimiter consistency)
	if isCSV(header) {
		meta.MIMEType = "text/csv"
		meta.Format = "csv"
		meta.MediaType = MediaTypeStructured
		return meta
	}

	// 10. Structured Text (Plain text / Log / Config)
	if isPlainText(header) {
		meta.MIMEType = "text/plain"
		meta.Format = "text"
		meta.MediaType = MediaTypeStructured
		return meta
	}

	// 11. SQLite Database: "SQLite format 3\000"
	if len(header) >= 16 && bytes.Equal(header[:16], []byte("SQLite format 3\000")) {
		meta.MIMEType = "application/vnd.sqlite3"
		meta.Format = "sqlite3"
		meta.MediaType = MediaTypeStructured
		return meta
	}

	// Fallback generic binary
	return meta
}

// isCSV checks if the initial text looks like structured comma-separated records.
func isCSV(data []byte) bool {
	if !isPlainText(data) {
		return false
	}
	lines := bytes.Split(data, []byte("\n"))
	if len(lines) < 2 {
		return false
	}
	firstLineCommas := bytes.Count(lines[0], []byte(","))
	if firstLineCommas >= 1 {
		secondLineCommas := bytes.Count(lines[1], []byte(","))
		return firstLineCommas == secondLineCommas
	}
	return false
}

// isPlainText checks whether the header contains ASCII/UTF-8 text characters without binary control codes.
func isPlainText(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	checkLen := min(len(data), 512)
	for i := 0; i < checkLen; i++ {
		b := data[i]
		if b == 0 {
			return false
		}
		if (b < 32 && b != '\n' && b != '\r' && b != '\t') || b == 0x7F {
			return false
		}
	}
	return true
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

