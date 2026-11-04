package router

import (
	"fmt"
	"iris/pkg/scanner"
)

// CodecID represents the target compression codec.
type CodecID string

const (
	CodecOpenZL CodecID = "OPENZL"
	CodecAVIF   CodecID = "AVIF"
	CodecAV1    CodecID = "AV1"
)

// CodecOptions holds tuning parameters for the selected compression engine.
type CodecOptions struct {
	Level           int               `json:"level,omitempty"`             // Compression level (1-9)
	Quality         int               `json:"quality,omitempty"`           // Visual quality (1-100) for AVIF/AV1
	GOPSize         int               `json:"gop_size,omitempty"`          // Keyframe interval for AV1 video
	TargetChunkSize int               `json:"target_chunk_size,omitempty"` // Default target chunk size
	CustomParams    map[string]string `json:"custom_params,omitempty"`
}

// RouteDecision contains the selected codec and routing rationale.
type RouteDecision struct {
	CodecID   CodecID      `json:"codec_id"`
	Reason    string       `json:"reason"`
	MediaType scanner.MediaType `json:"media_type"`
	Options   CodecOptions `json:"options"`
}

// Router determines which compression engine should process the file based on scanned metadata.
type Router struct {
	defaultOpenZLLevel int
	defaultAVIFQuality int
	defaultAV1GOP      int
	defaultChunkSize   int
}

// NewRouter creates a new compression router with sensible defaults.
func NewRouter() *Router {
	return &Router{
		defaultOpenZLLevel: 6,
		defaultAVIFQuality: 85,
		defaultAV1GOP:      30,          // Split at every 30 frames (e.g. 1 sec at 30fps)
		defaultChunkSize:   256 * 1024,  // 256 KiB default storage object size
	}
}

// Route inspects the file metadata and selects the appropriate compression engine.
func (r *Router) Route(meta *scanner.FileMetadata) (*RouteDecision, error) {
	if meta == nil {
		return nil, fmt.Errorf("cannot route nil metadata")
	}

	opts := CodecOptions{
		TargetChunkSize: r.defaultChunkSize,
		CustomParams:    make(map[string]string),
	}

	switch meta.MediaType {
	case scanner.MediaTypeVideo:
		opts.Quality = 60
		opts.GOPSize = r.defaultAV1GOP
		return &RouteDecision{
			CodecID:   CodecAV1,
			Reason:    fmt.Sprintf("Video format detected (%s / %s); routed to AV1 progressive media encoder with GOP boundary alignment", meta.Format, meta.MIMEType),
			MediaType: meta.MediaType,
			Options:   opts,
		}, nil

	case scanner.MediaTypeImage:
		opts.Quality = r.defaultAVIFQuality
		return &RouteDecision{
			CodecID:   CodecAVIF,
			Reason:    fmt.Sprintf("Static image format detected (%s / %s); routed to AVIF intra-frame image codec", meta.Format, meta.MIMEType),
			MediaType: meta.MediaType,
			Options:   opts,
		}, nil

	case scanner.MediaTypeStructured:
		opts.Level = r.defaultOpenZLLevel
		return &RouteDecision{
			CodecID:   CodecOpenZL,
			Reason:    fmt.Sprintf("Structured/tabular data detected (%s / %s); routed to OpenZL structured dictionary & entropy compressor", meta.Format, meta.MIMEType),
			MediaType: meta.MediaType,
			Options:   opts,
		}, nil

	case scanner.MediaTypeBinary, scanner.MediaTypeUnknown:
		fallthrough
	default:
		opts.Level = r.defaultOpenZLLevel
		return &RouteDecision{
			CodecID:   CodecOpenZL,
			Reason:    fmt.Sprintf("Binary data stream detected (%s / %s); routed to OpenZL general binary compressor", meta.Format, meta.MIMEType),
			MediaType: meta.MediaType,
			Options:   opts,
		}, nil
	}
}
