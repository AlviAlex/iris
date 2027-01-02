package detector

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// AnalysisOutcome classifies the Analyzer's conservative routing posture for an uploaded stream.
type AnalysisOutcome string

const (
	OutcomeSupportedCandidate AnalysisOutcome = "SUPPORTED_CANDIDATE"
	OutcomeUnsupported        AnalysisOutcome = "UNSUPPORTED"
	OutcomeAmbiguous          AnalysisOutcome = "AMBIGUOUS"
	OutcomeMalformed          AnalysisOutcome = "MALFORMED"
)

// Category groups detected formats into engine-level families.
type Category string

const (
	CategoryText     Category = "text"
	CategoryImage    Category = "image"
	CategoryVideo    Category = "video"
	CategoryAudio    Category = "audio"
	CategoryArchive  Category = "archive"
	CategoryDocument Category = "document"
	CategoryBinary   Category = "binary"
	CategoryUnknown  Category = "unknown"
)

// FormatSpec defines an explicitly supported format in the registry.
type FormatSpec struct {
	ID            string   `json:"id"`
	Category      Category `json:"category"`
	MIMEType      string   `json:"mime_type"`
	PreCompressed bool     `json:"pre_compressed"`
	Description   string   `json:"description"`
}

// DetectionResult holds the outcome of bounded format inspection.
type DetectionResult struct {
	Outcome       AnalysisOutcome `json:"outcome"`
	OutcomeReason string          `json:"outcome_reason,omitempty"`
	Format        string          `json:"format"`
	Category      Category        `json:"category"`
	MIMEType      string          `json:"mime_type"`
	PreCompressed bool            `json:"pre_compressed"`
	SignatureHex  string          `json:"signature_hex"`
	Confidence    string          `json:"confidence"` // "signature", "heuristic", "hint", "fallback"
	TextEligible  bool            `json:"text_eligible"`
}

// Registry performs bounded format detection using magic bytes, structural checks, and hints.
// It never trusts file extensions alone and treats ambiguous/malformed inputs conservatively.
type Registry struct {
	specs     map[string]FormatSpec
	sniffSize int
}

// NewRegistry creates a format detector registry with all Phase 1-2 explicit formats.
func NewRegistry() *Registry {
	specs := map[string]FormatSpec{
		// Text formats (Phase 2 primary targets)
		"txt":  {ID: "txt", Category: CategoryText, MIMEType: "text/plain", Description: "Plain UTF-8/ASCII text"},
		"json": {ID: "json", Category: CategoryText, MIMEType: "application/json", Description: "JSON document"},
		"csv":  {ID: "csv", Category: CategoryText, MIMEType: "text/csv", Description: "Comma-separated tabular text"},
		"xml":  {ID: "xml", Category: CategoryText, MIMEType: "application/xml", Description: "XML document"},
		"log":  {ID: "log", Category: CategoryText, MIMEType: "text/plain", Description: "Structured or line-oriented log text"},

		// Image formats
		"jpeg": {ID: "jpeg", Category: CategoryImage, MIMEType: "image/jpeg", PreCompressed: true, Description: "JPEG image"},
		"png":  {ID: "png", Category: CategoryImage, MIMEType: "image/png", PreCompressed: true, Description: "PNG image"},
		"tiff": {ID: "tiff", Category: CategoryImage, MIMEType: "image/tiff", Description: "TIFF image"},
		"webp": {ID: "webp", Category: CategoryImage, MIMEType: "image/webp", PreCompressed: true, Description: "WebP image"},
		"gif":  {ID: "gif", Category: CategoryImage, MIMEType: "image/gif", PreCompressed: true, Description: "GIF image"},
		"avif": {ID: "avif", Category: CategoryImage, MIMEType: "image/avif", PreCompressed: true, Description: "AVIF image"},

		// Video & audio containers
		"mp4":  {ID: "mp4", Category: CategoryVideo, MIMEType: "video/mp4", PreCompressed: true, Description: "MP4 container"},
		"mov":  {ID: "mov", Category: CategoryVideo, MIMEType: "video/quicktime", PreCompressed: true, Description: "QuickTime container"},
		"mkv":  {ID: "mkv", Category: CategoryVideo, MIMEType: "video/x-matroska", PreCompressed: true, Description: "Matroska/WebM container"},
		"avi":  {ID: "avi", Category: CategoryVideo, MIMEType: "video/x-msvideo", PreCompressed: false, Description: "AVI container"},
		"y4m":  {ID: "y4m", Category: CategoryVideo, MIMEType: "video/x-yuv4mpeg2", PreCompressed: false, Description: "YUV4MPEG2 raw video container"},
		"mp3":  {ID: "mp3", Category: CategoryAudio, MIMEType: "audio/mpeg", PreCompressed: true, Description: "MP3 audio"},
		"flac": {ID: "flac", Category: CategoryAudio, MIMEType: "audio/flac", PreCompressed: true, Description: "FLAC audio"},

		// Pre-compressed archives, documents & binaries
		"zip":     {ID: "zip", Category: CategoryArchive, MIMEType: "application/zip", PreCompressed: true, Description: "ZIP archive"},
		"docx":    {ID: "docx", Category: CategoryDocument, MIMEType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document", PreCompressed: true, Description: "OOXML Word document"},
		"xlsx":    {ID: "xlsx", Category: CategoryDocument, MIMEType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", PreCompressed: true, Description: "OOXML Excel workbook"},
		"pptx":    {ID: "pptx", Category: CategoryDocument, MIMEType: "application/vnd.openxmlformats-officedocument.presentationml.presentation", PreCompressed: true, Description: "OOXML PowerPoint deck"},
		"gzip":    {ID: "gzip", Category: CategoryArchive, MIMEType: "application/gzip", PreCompressed: true, Description: "Gzip stream"},
		"7z":      {ID: "7z", Category: CategoryArchive, MIMEType: "application/x-7z-compressed", PreCompressed: true, Description: "7-Zip archive"},
		"rar":     {ID: "rar", Category: CategoryArchive, MIMEType: "application/vnd.rar", PreCompressed: true, Description: "RAR archive"},
		"zstd":    {ID: "zstd", Category: CategoryArchive, MIMEType: "application/zstd", PreCompressed: true, Description: "Zstandard stream"},
		"xz":      {ID: "xz", Category: CategoryArchive, MIMEType: "application/x-xz", PreCompressed: true, Description: "XZ/LZMA2 stream"},
		"pdf":     {ID: "pdf", Category: CategoryDocument, MIMEType: "application/pdf", PreCompressed: true, Description: "PDF document"},
		"exe":     {ID: "exe", Category: CategoryBinary, MIMEType: "application/vnd.microsoft.portable-executable", Description: "Windows PE executable"},
		"elf":     {ID: "elf", Category: CategoryBinary, MIMEType: "application/x-elf", Description: "ELF executable"},
		"sqlite3": {ID: "sqlite3", Category: CategoryBinary, MIMEType: "application/vnd.sqlite3", Description: "SQLite database"},
		"tar":     {ID: "tar", Category: CategoryBinary, MIMEType: "application/x-tar", Description: "POSIX ustar TAR archive"},
		"binary":  {ID: "binary", Category: CategoryBinary, MIMEType: "application/octet-stream", Description: "Opaque binary data"},
	}

	return &Registry{
		specs:     specs,
		sniffSize: 8192,
	}
}

// SupportedFormats returns a copy of all registered format specs.
func (r *Registry) SupportedFormats() []FormatSpec {
	out := make([]FormatSpec, 0, len(r.specs))
	for _, s := range r.specs {
		out = append(out, s)
	}
	return out
}

// LookupFormat returns the FormatSpec for a known format ID.
func (r *Registry) LookupFormat(formatID string) (FormatSpec, bool) {
	s, ok := r.specs[formatID]
	return s, ok
}

// DetectStream peeks up to 8 KiB from src without consuming bytes and returns the format
// along with a reader that still yields the full original stream from byte 0.
func (r *Registry) DetectStream(src io.Reader, filenameHint, mimeHint string) (DetectionResult, io.Reader, error) {
	br := bufio.NewReaderSize(src, r.sniffSize)
	header, err := br.Peek(r.sniffSize)
	if err != nil && err != io.EOF && err != bufio.ErrBufferFull && len(header) == 0 {
		return DetectionResult{}, nil, fmt.Errorf("peek header: %w", err)
	}
	res := r.DetectBytes(header, filenameHint, mimeHint)
	return res, br, nil
}

// DetectBytes inspects a bounded header slice along with optional filename and MIME hints.
func (r *Registry) DetectBytes(header []byte, filenameHint, mimeHint string) DetectionResult {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(filenameHint)))
	mimeHint = strings.ToLower(strings.TrimSpace(mimeHint))

	sigHex := ""
	if len(header) > 0 {
		sigHex = fmt.Sprintf("%X", header[:min(len(header), 8)])
	}

	build := func(formatID, confidence string, outcome AnalysisOutcome, reason string) DetectionResult {
		spec, ok := r.specs[formatID]
		if !ok {
			spec = FormatSpec{ID: "unknown", Category: CategoryUnknown, MIMEType: "application/octet-stream"}
		}
		return DetectionResult{
			Outcome:       outcome,
			OutcomeReason: reason,
			Format:        spec.ID,
			Category:      spec.Category,
			MIMEType:      spec.MIMEType,
			PreCompressed: spec.PreCompressed,
			SignatureHex:  sigHex,
			Confidence:    confidence,
			TextEligible:  spec.Category == CategoryText && outcome == OutcomeSupportedCandidate,
		}
	}

	if len(header) == 0 {
		return build("binary", "fallback", OutcomeUnsupported, "empty 0-byte stream")
	}

	// 0. Conservative structural validation for truncated/malformed magic prefixes.
	if len(header) >= 4 && len(header) < 8 && bytes.Equal(header[:4], []byte{0x89, 'P', 'N', 'G'}) {
		return build("png", "signature", OutcomeMalformed, "truncated PNG signature")
	}
	if len(header) >= 8 && bytes.Equal(header[:8], []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}) {
		if len(header) >= 16 && string(header[12:16]) != "IHDR" {
			return build("png", "signature", OutcomeMalformed, "PNG header missing IHDR chunk")
		}
		return build("png", "signature", OutcomeSupportedCandidate, "valid PNG image header")
	}
	if len(header) >= 2 && header[0] == 0xFF && header[1] == 0xD8 && (len(header) < 3 || header[2] != 0xFF) {
		return build("jpeg", "signature", OutcomeMalformed, "truncated or invalid JPEG marker prefix")
	}
	if len(header) >= 4 && len(header) < 12 && bytes.Equal(header[:4], []byte("RIFF")) {
		return build("unknown", "signature", OutcomeMalformed, "truncated RIFF container header")
	}
	if len(header) >= 5 && bytes.Equal(header[:5], []byte("%PDF-")) && (len(header) < 8 || header[5] < '0' || header[5] > '9' || header[6] != '.' || header[7] < '0' || header[7] > '9') {
		return build("pdf", "signature", OutcomeMalformed, "malformed or truncated PDF header")
	}
	if len(header) >= 8 && bytes.Equal(header[4:8], []byte("ftyp")) {
		boxSize := binary.BigEndian.Uint32(header[:4])
		if len(header) < 12 || (boxSize > 0 && boxSize < 12) {
			return build("mp4", "signature", OutcomeMalformed, "truncated or invalid ISO-BMFF ftyp box")
		}
	}

	// 1. Strict magic-byte signatures (always take precedence over hints/extensions)
	switch {
	case len(header) >= 5 && bytes.Equal(header[:5], []byte("%PDF-")):
		if bytes.Contains(header, []byte("/Encrypt")) {
			return build("pdf", "signature", OutcomeUnsupported, "encrypted PDF retained as identity")
		}
		return build("pdf", "signature", OutcomeSupportedCandidate, "PDF document routed for lossless reversible verification")
	case len(header) >= 4 && bytes.Equal(header[:4], []byte{0x50, 0x4B, 0x03, 0x04}):
		switch ext {
		case ".docx":
			return build("docx", "signature", OutcomeUnsupported, "OOXML document retained as identity pending codec gate")
		case ".xlsx":
			return build("xlsx", "signature", OutcomeUnsupported, "OOXML spreadsheet retained as identity pending codec gate")
		case ".pptx":
			return build("pptx", "signature", OutcomeUnsupported, "OOXML presentation retained as identity pending codec gate")
		default:
			if len(header) >= 30 {
				flags := binary.LittleEndian.Uint16(header[6:8])
				method := binary.LittleEndian.Uint16(header[8:10])
				if (flags&0x1) == 0 && method == 0 {
					return build("zip", "signature", OutcomeSupportedCandidate, "ZIP archive with Store entry routed for byte-exact partition")
				}
			}
			return build("zip", "signature", OutcomeUnsupported, "ZIP archive already deflated or encrypted; retained as identity")
		}
	case len(header) >= 2 && header[0] == 0x1F && header[1] == 0x8B:
		return build("gzip", "signature", OutcomeUnsupported, "gzip stream already compressed")
	case len(header) >= 6 && bytes.Equal(header[:6], []byte{0x37, 0x7A, 0xBC, 0xAF, 0x27, 0x1C}):
		return build("7z", "signature", OutcomeUnsupported, "7z archive already compressed")
	case len(header) >= 6 && bytes.Equal(header[:6], []byte("Rar!\x1A\x07")):
		return build("rar", "signature", OutcomeUnsupported, "RAR archive already compressed")
	case len(header) >= 4 && bytes.Equal(header[:4], []byte{0x28, 0xB5, 0x2F, 0xFD}):
		return build("zstd", "signature", OutcomeUnsupported, "zstd stream already compressed")
	case len(header) >= 6 && bytes.Equal(header[:6], []byte{0xFD, 0x37, 0x7A, 0x58, 0x5A, 0x00}):
		return build("xz", "signature", OutcomeUnsupported, "xz stream already compressed")
	case len(header) >= 3 && header[0] == 0xFF && header[1] == 0xD8 && header[2] == 0xFF:
		return build("jpeg", "signature", OutcomeSupportedCandidate, "JPEG image routed to image engine")
	case len(header) >= 4 && (bytes.Equal(header[:4], []byte{'I', 'I', '*', 0x00}) || bytes.Equal(header[:4], []byte{'M', 'M', 0x00, '*'})):
		return build("tiff", "signature", OutcomeSupportedCandidate, "TIFF image routed to image engine")
	case len(header) >= 6 && (bytes.Equal(header[:6], []byte("GIF87a")) || bytes.Equal(header[:6], []byte("GIF89a"))):
		return build("gif", "signature", OutcomeSupportedCandidate, "GIF image routed to image engine")
	case len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("WEBP")):
		return build("webp", "signature", OutcomeSupportedCandidate, "WebP image routed to image engine")
	case len(header) >= 12 && bytes.Equal(header[:4], []byte("RIFF")) && bytes.Equal(header[8:12], []byte("AVI ")):
		return build("avi", "signature", OutcomeSupportedCandidate, "AVI container routed to video engine")
	case len(header) >= 12 && bytes.Equal(header[4:8], []byte("ftyp")):
		brand := string(header[8:12])
		if strings.HasPrefix(brand, "avif") || strings.HasPrefix(brand, "avis") {
			return build("avif", "signature", OutcomeSupportedCandidate, "AVIF image routed to image engine")
		}
		if strings.HasPrefix(brand, "qt") {
			return build("mov", "signature", OutcomeSupportedCandidate, "QuickTime container routed to video engine")
		}
		return build("mp4", "signature", OutcomeSupportedCandidate, "MP4 container routed to video engine")
	case len(header) >= 4 && bytes.Equal(header[:4], []byte{0x1A, 0x45, 0xDF, 0xA3}):
		return build("mkv", "signature", OutcomeSupportedCandidate, "Matroska container routed to video engine")
	case len(header) >= 10 && bytes.Equal(header[:10], []byte("YUV4MPEG2 ")):
		return build("y4m", "signature", OutcomeSupportedCandidate, "YUV4MPEG2 raw video routed to video engine V2")
	case len(header) >= 4 && bytes.Equal(header[:4], []byte("fLaC")):
		return build("flac", "signature", OutcomeUnsupported, "FLAC audio currently unsupported")
	case len(header) >= 3 && bytes.Equal(header[:3], []byte("ID3")):
		return build("mp3", "signature", OutcomeUnsupported, "MP3 audio currently unsupported")
	case len(header) >= 16 && bytes.Equal(header[:16], []byte("SQLite format 3\x00")):
		return build("sqlite3", "signature", OutcomeSupportedCandidate, "SQLite database routed to generic binary capability")
	case len(header) >= 263 && bytes.Equal(header[257:262], []byte("ustar")):
		return build("tar", "signature", OutcomeSupportedCandidate, "POSIX ustar TAR archive routed to generic binary capability")
	case len(header) >= 4 && bytes.Equal(header[:4], []byte{0x7F, 'E', 'L', 'F'}):
		return build("elf", "signature", OutcomeSupportedCandidate, "ELF binary routed to generic binary capability")
	case len(header) >= 2 && header[0] == 'M' && header[1] == 'Z':
		return build("exe", "signature", OutcomeSupportedCandidate, "PE executable routed to generic binary capability")
	}

	// 2. Text validation: only bytes proven to be valid UTF-8/ASCII text without binary control codes qualify.
	if isValidTextPrefix(header) {
		trimmed := bytes.TrimSpace(stripUTF8BOM(header))

		// JSON structural check (avoid misclassifying "[INFO] ..." logs as JSON)
		if looksLikeJSON(trimmed, ext, mimeHint) {
			return build("json", "heuristic", OutcomeSupportedCandidate, "JSON text eligible for text engine")
		}
		// XML structural check
		if looksLikeXML(trimmed, ext, mimeHint) {
			return build("xml", "heuristic", OutcomeSupportedCandidate, "XML text eligible for text engine")
		}
		// CSV structural check
		if looksLikeCSV(trimmed, ext, mimeHint) {
			return build("csv", "heuristic", OutcomeSupportedCandidate, "CSV text eligible for text engine")
		}
		// Log check
		if ext == ".log" || looksLikeLog(trimmed) {
			return build("log", "heuristic", OutcomeSupportedCandidate, "log text eligible for text engine")
		}
		// Conservative conflict check: plain text pretending to be media/archive/executable is ambiguous.
		if isExplicitBinaryOrMediaExtension(ext) {
			return build("unknown", "fallback", OutcomeAmbiguous, fmt.Sprintf("extension %q conflicts with plain UTF-8 text content", ext))
		}
		return build("txt", "heuristic", OutcomeSupportedCandidate, "plain text eligible for text engine")
	}

	// 3. Fallback non-text binary inspection: detect spoofed text/media hints vs genuine raw binary.
	if isExplicitTextExtension(ext) || strings.HasPrefix(mimeHint, "text/") || strings.Contains(mimeHint, "json") || strings.Contains(mimeHint, "xml") {
		return build("binary", "fallback", OutcomeAmbiguous, "non-text binary payload conflicts with text filename/MIME hint")
	}
	if isExplicitBinaryOrMediaExtension(ext) {
		return build("binary", "fallback", OutcomeAmbiguous, fmt.Sprintf("filename extension %q lacks matching magic signature", ext))
	}
	return build("binary", "fallback", OutcomeSupportedCandidate, "untyped binary stream eligible for generic binary capability")
}

// OutcomeForFormat derives the default AnalysisOutcome for catalog metadata already stored on an object.
func (r *Registry) OutcomeForFormat(formatID string, cat Category) (AnalysisOutcome, string) {
	switch cat {
	case CategoryText:
		return OutcomeSupportedCandidate, "text format routed to text engine"
	case CategoryImage:
		return OutcomeSupportedCandidate, "image format routed to image engine"
	case CategoryVideo:
		return OutcomeSupportedCandidate, "video format routed to video engine"
	case CategoryBinary:
		return OutcomeSupportedCandidate, "binary format routed to generic binary capability"
	case CategoryDocument:
		if formatID == "pdf" {
			return OutcomeSupportedCandidate, "PDF document routed to shared generic binary capability"
		}
		return OutcomeUnsupported, fmt.Sprintf("format %q (%s) unsupported for transformation", formatID, cat)
	case CategoryArchive:
		if formatID == "zip" {
			return OutcomeSupportedCandidate, "ZIP archive routed to shared generic binary capability"
		}
		return OutcomeUnsupported, fmt.Sprintf("format %q (%s) unsupported for transformation", formatID, cat)
	case CategoryUnknown:
		return OutcomeAmbiguous, "unknown or ambiguous format"
	default:
		return OutcomeUnsupported, fmt.Sprintf("format %q (%s) unsupported for transformation", formatID, cat)
	}
}

func isExplicitTextExtension(ext string) bool {
	switch ext {
	case ".txt", ".json", ".csv", ".xml", ".log", ".md", ".yaml", ".yml":
		return true
	default:
		return false
	}
}

func isExplicitBinaryOrMediaExtension(ext string) bool {
	switch ext {
	case ".jpg", ".jpeg", ".png", ".tiff", ".tif", ".webp", ".gif", ".avif",
		".mp4", ".mov", ".mkv", ".avi", ".y4m", ".yuv", ".rawvideo", ".mp3", ".flac",
		".pdf", ".docx", ".xlsx", ".pptx", ".zip", ".gz", ".7z", ".rar", ".xz", ".zst",
		".exe", ".elf", ".tar":
		return true
	default:
		return false
	}
}

func stripUTF8BOM(b []byte) []byte {
	return bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
}

// isValidTextPrefix verifies there are no NUL or invalid control bytes and that bytes form valid UTF-8
// (allowing an incomplete multi-byte rune only at the very end of a truncated peek buffer).
func isValidTextPrefix(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	// Strip at most 3 trailing continuation bytes if cut mid-rune at sniff boundary
	check := data
	for trim := 0; trim < 3 && len(check) > 0 && !utf8.Valid(check); trim++ {
		if utf8.RuneStart(check[len(check)-1]) {
			check = check[:len(check)-1]
			break
		}
		check = check[:len(check)-1]
	}
	if len(check) == 0 || !utf8.Valid(check) {
		return false
	}
	for _, b := range check {
		if b == 0 || b == 0x7F || (b < 0x20 && b != '\n' && b != '\r' && b != '\t') {
			return false
		}
	}
	return true
}

func looksLikeJSON(trimmed []byte, ext, mimeHint string) bool {
	if len(trimmed) == 0 {
		return false
	}
	if trimmed[0] == '{' {
		// Object literal: require " after whitespace or closing }
		rest := bytes.TrimSpace(trimmed[1:])
		return len(rest) == 0 || rest[0] == '"' || rest[0] == '}'
	}
	if trimmed[0] == '[' {
		rest := bytes.TrimSpace(trimmed[1:])
		if len(rest) == 0 {
			return ext == ".json" || strings.Contains(mimeHint, "json")
		}
		return rest[0] == '{' || rest[0] == '[' || rest[0] == '"' || rest[0] == ']' || (rest[0] >= '0' && rest[0] <= '9')
	}
	return false
}

func looksLikeXML(trimmed []byte, ext, mimeHint string) bool {
	if bytes.HasPrefix(trimmed, []byte("<?xml")) {
		return true
	}
	if len(trimmed) >= 3 && trimmed[0] == '<' && ((trimmed[1] >= 'a' && trimmed[1] <= 'z') || (trimmed[1] >= 'A' && trimmed[1] <= 'Z') || trimmed[1] == '!') {
		return bytes.IndexByte(trimmed, '>') > 1 && (ext == ".xml" || strings.Contains(mimeHint, "xml") || bytes.Contains(trimmed, []byte("</")))
	}
	return false
}

func looksLikeCSV(trimmed []byte, ext, mimeHint string) bool {
	lines := bytes.Split(trimmed, []byte("\n"))
	if len(lines) < 2 {
		return false
	}
	c0 := bytes.Count(lines[0], []byte(","))
	if c0 < 1 {
		return false
	}
	// Require consistent comma count across at least 2 non-empty lines
	matches := 0
	for i := 1; i < len(lines) && i < 5; i++ {
		line := bytes.TrimSpace(lines[i])
		if len(line) == 0 {
			continue
		}
		if bytes.Count(line, []byte(",")) == c0 {
			matches++
		}
	}
	if matches >= 1 {
		return true
	}
	return (ext == ".csv" || mimeHint == "text/csv") && c0 >= 1
}

func looksLikeLog(trimmed []byte) bool {
	if len(trimmed) < 10 {
		return false
	}
	firstLineEnd := bytes.IndexByte(trimmed, '\n')
	line := trimmed
	if firstLineEnd > 0 {
		line = trimmed[:firstLineEnd]
	}
	upper := bytes.ToUpper(line)
	hasLevel := bytes.Contains(upper, []byte("INFO")) ||
		bytes.Contains(upper, []byte("WARN")) ||
		bytes.Contains(upper, []byte("ERROR")) ||
		bytes.Contains(upper, []byte("DEBUG"))
	hasDate := len(line) >= 10 && line[4] == '-' && line[7] == '-'
	return hasLevel && hasDate
}
