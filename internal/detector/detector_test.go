package detector_test

import (
	"bytes"
	"io"
	"iris/internal/detector"
	"testing"
)

func TestDetectorFormatsAndPreservesStream(t *testing.T) {
	reg := detector.NewRegistry()

	tests := []struct {
		name         string
		filename     string
		mimeHint     string
		payload      []byte
		wantFormat   string
		wantText     bool
		wantPreComp  bool
	}{
		{
			name:       "JSON object",
			filename:   "data.bin", // wrong extension; must inspect bytes
			payload:    []byte(`{"service":"iris","ok":true}`),
			wantFormat: "json",
			wantText:   true,
		},
		{
			name:       "CSV table",
			filename:   "export.dat",
			payload:    []byte("id,name,score\n1,alice,99\n2,bob,88\n"),
			wantFormat: "csv",
			wantText:   true,
		},
		{
			name:       "XML document",
			filename:   "config.txt",
			payload:    []byte("<?xml version=\"1.0\"?>\n<iris><ok>true</ok></iris>"),
			wantFormat: "xml",
			wantText:   true,
		},
		{
			name:       "Log lines starting with bracket",
			filename:   "app.log",
			payload:    []byte("2026-12-13 10:00:00 INFO [worker] started\n2026-12-13 10:00:01 WARN [worker] retry\n"),
			wantFormat: "log",
			wantText:   true,
		},
		{
			name:       "Plain UTF-8 text with CRLF",
			filename:   "notes.txt",
			payload:    []byte("Hello IRIS!\r\nLine 2\r\n"),
			wantFormat: "txt",
			wantText:   true,
		},
		{
			name:        "PDF signature overrides txt extension",
			filename:    "fake.txt",
			payload:     []byte("%PDF-1.7\n%\xe2\xe3\xcf\xd3"),
			wantFormat:  "pdf",
			wantText:    false,
			wantPreComp: true,
		},
		{
			name:        "JPEG signature",
			filename:    "photo.jpg",
			payload:     []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10},
			wantFormat:  "jpeg",
			wantText:    false,
			wantPreComp: true,
		},
		{
			name:       "Binary with NUL byte disguised as txt",
			filename:   "evil.txt",
			payload:    []byte("looks like text\x00binary"),
			wantFormat: "binary",
			wantText:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			det, r, err := reg.DetectStream(bytes.NewReader(tc.payload), tc.filename, tc.mimeHint)
			if err != nil {
				t.Fatalf("DetectStream: %v", err)
			}
			if det.Format != tc.wantFormat {
				t.Errorf("format got %q, want %q", det.Format, tc.wantFormat)
			}
			if det.TextEligible != tc.wantText {
				t.Errorf("TextEligible got %v, want %v", det.TextEligible, tc.wantText)
			}
			if det.PreCompressed != tc.wantPreComp {
				t.Errorf("PreCompressed got %v, want %v", det.PreCompressed, tc.wantPreComp)
			}
			gotAll, err := io.ReadAll(r)
			if err != nil {
				t.Fatalf("ReadAll: %v", err)
			}
			if !bytes.Equal(gotAll, tc.payload) {
				t.Fatal("stream bytes modified by detector")
			}
		})
	}
}

func TestDetectorFourOutcomes(t *testing.T) {
	reg := detector.NewRegistry()

	cases := []struct {
		name        string
		filename    string
		mime        string
		payload     []byte
		wantOutcome detector.AnalysisOutcome
		wantFormat  string
	}{
		{
			name:        "SUPPORTED_CANDIDATE valid TIFF image",
			filename:    "scan.tiff",
			payload:     append([]byte{'I', 'I', '*', 0x00, 0x08, 0x00, 0x00, 0x00}, make([]byte, 32)...),
			wantOutcome: detector.OutcomeSupportedCandidate,
			wantFormat:  "tiff",
		},
		{
			name:        "UNSUPPORTED pre-compressed gzip",
			filename:    "archive.gz",
			payload:     []byte{0x1F, 0x8B, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00},
			wantOutcome: detector.OutcomeUnsupported,
			wantFormat:  "gzip",
		},
		{
			name:        "AMBIGUOUS plain text pretending to be png",
			filename:    "not_an_image.png",
			payload:     []byte("Just ordinary plain ASCII prose with no image header.\n"),
			wantOutcome: detector.OutcomeAmbiguous,
			wantFormat:  "unknown",
		},
		{
			name:        "AMBIGUOUS binary bytes pretending to be txt",
			filename:    "evil.txt",
			payload:     []byte("binary\x00payload\xFF\xFE"),
			wantOutcome: detector.OutcomeAmbiguous,
			wantFormat:  "binary",
		},
		{
			name:        "MALFORMED truncated PNG missing IHDR",
			filename:    "broken.png",
			payload:     []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 13, 'B', 'A', 'D', 'X'},
			wantOutcome: detector.OutcomeMalformed,
			wantFormat:  "png",
		},
		{
			name:        "MALFORMED truncated RIFF header",
			filename:    "short.avi",
			payload:     []byte("RIFF\x10\x00"),
			wantOutcome: detector.OutcomeMalformed,
			wantFormat:  "unknown",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			det := reg.DetectBytes(tc.payload, tc.filename, tc.mime)
			if det.Outcome != tc.wantOutcome {
				t.Fatalf("outcome got %q, want %q (reason=%s)", det.Outcome, tc.wantOutcome, det.OutcomeReason)
			}
			if det.Format != tc.wantFormat {
				t.Fatalf("format got %q, want %q", det.Format, tc.wantFormat)
			}
		})
	}
}

