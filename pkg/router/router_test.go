package router

import (
	"iris/pkg/scanner"
	"testing"
)

func TestRouterDecisions(t *testing.T) {
	r := NewRouter()

	tests := []struct {
		name          string
		meta          *scanner.FileMetadata
		expectedCodec CodecID
	}{
		{
			name: "Video to AV1",
			meta: &scanner.FileMetadata{
				MIMEType:  "video/mp4",
				Format:    "mp4",
				MediaType: scanner.MediaTypeVideo,
			},
			expectedCodec: CodecAV1,
		},
		{
			name: "Image to AVIF",
			meta: &scanner.FileMetadata{
				MIMEType:  "image/png",
				Format:    "png",
				MediaType: scanner.MediaTypeImage,
			},
			expectedCodec: CodecAVIF,
		},
		{
			name: "JSON to OpenZL",
			meta: &scanner.FileMetadata{
				MIMEType:  "application/json",
				Format:    "json",
				MediaType: scanner.MediaTypeStructured,
			},
			expectedCodec: CodecOpenZL,
		},
		{
			name: "Binary to OpenZL",
			meta: &scanner.FileMetadata{
				MIMEType:  "application/octet-stream",
				Format:    "binary",
				MediaType: scanner.MediaTypeBinary,
			},
			expectedCodec: CodecOpenZL,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decision, err := r.Route(tt.meta)
			if err != nil {
				t.Fatalf("Route failed: %v", err)
			}
			if decision.CodecID != tt.expectedCodec {
				t.Errorf("expected codec %s, got %s", tt.expectedCodec, decision.CodecID)
			}
		})
	}
}
