package text

import (
	"bytes"
	"unicode/utf8"
)

// TextProfile summarizes read-only structural traits observed in a bounded text prefix
// so profile decisions never alter whitespace, BOM, encoding, or line endings.
type TextProfile struct {
	Format          string `json:"format"`
	ValidUTF8       bool   `json:"valid_utf8"`
	HasUTF8BOM      bool   `json:"has_utf8_bom"`
	LineEndings     string `json:"line_endings"` // "crlf", "lf", "mixed", "none"
	TrailingNewline bool   `json:"trailing_newline"`
	LineCount       int    `json:"line_count"`
}

// AnalyzeProfile inspects sample without mutating a single byte.
func AnalyzeProfile(sample []byte, format string) TextProfile {
	valid := isValidTextBytes(sample)
	hasBOM := bytes.HasPrefix(sample, []byte{0xEF, 0xBB, 0xBF})

	crlfCount := bytes.Count(sample, []byte("\r\n"))
	lfTotal := bytes.Count(sample, []byte("\n"))
	bareLF := lfTotal - crlfCount

	lineEndings := "none"
	switch {
	case crlfCount > 0 && bareLF > 0:
		lineEndings = "mixed"
	case crlfCount > 0:
		lineEndings = "crlf"
	case bareLF > 0:
		lineEndings = "lf"
	}

	trailingNL := len(sample) > 0 && sample[len(sample)-1] == '\n'

	return TextProfile{
		Format:          format,
		ValidUTF8:       valid,
		HasUTF8BOM:      hasBOM,
		LineEndings:     lineEndings,
		TrailingNewline: trailingNL,
		LineCount:       lfTotal,
	}
}

// isValidTextBytes validates UTF-8 run boundaries (allowing up to 3 trailing bytes split at a sniff buffer)
// and rejects NUL or non-whitespace binary control characters.
func isValidTextBytes(data []byte) bool {
	if len(data) == 0 {
		return true
	}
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

