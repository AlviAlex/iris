package scanner

import (
	"bytes"
	"io"
	"testing"
)

func TestScannerDetect(t *testing.T) {
	s := NewScanner()

	tests := []struct {
		name          string
		input         []byte
		expectedMIME  string
		expectedClass MediaType
	}{
		{
			name:          "PNG Image",
			input:         []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 13, 'I', 'H', 'D', 'R', 0, 0, 1, 0, 0, 0, 0, 200},
			expectedMIME:  "image/png",
			expectedClass: MediaTypeImage,
		},
		{
			name:          "JPEG Image",
			input:         []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'},
			expectedMIME:  "image/jpeg",
			expectedClass: MediaTypeImage,
		},
		{
			name:          "IVF AV1 Video",
			input:         []byte{'D', 'K', 'I', 'F', 0, 0, 32, 0, 'A', 'V', '0', '1', 192, 7, 56, 4},
			expectedMIME:  "video/x-ivf",
			expectedClass: MediaTypeVideo,
		},
		{
			name:          "MP4 Video",
			input:         []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'},
			expectedMIME:  "video/mp4",
			expectedClass: MediaTypeVideo,
		},
		{
			name:          "AVIF Image",
			input:         []byte{0, 0, 0, 28, 'f', 't', 'y', 'p', 'a', 'v', 'i', 'f'},
			expectedMIME:  "image/avif",
			expectedClass: MediaTypeImage,
		},
		{
			name:          "Structured JSON",
			input:         []byte(`{"id": 101, "name": "iris_telemetry", "values": [1.2, 3.4]}`),
			expectedMIME:  "application/json",
			expectedClass: MediaTypeStructured,
		},
		{
			name:          "Structured CSV",
			input:         []byte("timestamp,metric,value\n2026-11-04T12:00:00Z,cpu,42.5\n2026-11-04T12:01:00Z,cpu,43.1\n"),
			expectedMIME:  "text/csv",
			expectedClass: MediaTypeStructured,
		},
		{
			name:          "Generic Binary",
			input:         []byte{0xDE, 0xAD, 0xBE, 0xEF, 0x00, 0x01, 0x02, 0x03},
			expectedMIME:  "application/octet-stream",
			expectedClass: MediaTypeBinary,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			meta, r, err := s.Scan(bytes.NewReader(tt.input))
			if err != nil {
				t.Fatalf("Scan failed: %v", err)
			}
			if meta.MIMEType != tt.expectedMIME {
				t.Errorf("expected MIME %s, got %s", tt.expectedMIME, meta.MIMEType)
			}
			if meta.MediaType != tt.expectedClass {
				t.Errorf("expected media type %s, got %s", tt.expectedClass, meta.MediaType)
			}

			// Verify the stream can still be read fully
			buf, err := io.ReadAll(r)
			if err != nil {
				t.Fatalf("failed to read stream back: %v", err)
			}
			if !bytes.Equal(buf, tt.input) {
				t.Errorf("reconstructed reader did not return original bytes")
			}
		})
	}
}
