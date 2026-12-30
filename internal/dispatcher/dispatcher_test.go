package dispatcher_test

import (
	"iris/internal/compression/generic"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/detector"
	"iris/internal/dispatcher"
	imgengine "iris/internal/engines/image"
	"iris/internal/engines/text"
	videngine "iris/internal/engines/video"
	"testing"
)

func TestDispatcherRoutingAndIsolation(t *testing.T) {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())

	disp := dispatcher.New(
		text.New(codecs),
		imgengine.New(codecs),
		videngine.New(codecs),
		generic.New(codecs),
	)

	cases := []struct {
		name     string
		det      detector.DetectionResult
		wantPath dispatcher.TargetPath
		wantNil  bool
	}{
		{
			name: "Supported text -> Text Engine",
			det: detector.DetectionResult{
				Outcome:      detector.OutcomeSupportedCandidate,
				Format:       "json",
				Category:     detector.CategoryText,
				TextEligible: true,
			},
			wantPath: dispatcher.PathText,
		},
		{
			name: "Supported TIFF -> Image Engine",
			det: detector.DetectionResult{
				Outcome:  detector.OutcomeSupportedCandidate,
				Format:   "tiff",
				Category: detector.CategoryImage,
			},
			wantPath: dispatcher.PathImage,
		},
		{
			name: "Supported AVI -> Video Engine",
			det: detector.DetectionResult{
				Outcome:  detector.OutcomeSupportedCandidate,
				Format:   "avi",
				Category: detector.CategoryVideo,
			},
			wantPath: dispatcher.PathVideo,
		},
		{
			name: "Supported SQLite -> Shared Generic Binary Capability",
			det: detector.DetectionResult{
				Outcome:  detector.OutcomeSupportedCandidate,
				Format:   "sqlite3",
				Category: detector.CategoryBinary,
			},
			wantPath: dispatcher.PathGeneric,
		},
		{
			name: "Malformed -> Identity",
			det: detector.DetectionResult{
				Outcome:       detector.OutcomeMalformed,
				OutcomeReason: "corrupt header",
				Format:        "png",
				Category:      detector.CategoryImage,
			},
			wantPath: dispatcher.PathIdentity,
			wantNil:  true,
		},
		{
			name: "Ambiguous -> Identity",
			det: detector.DetectionResult{
				Outcome:       detector.OutcomeAmbiguous,
				OutcomeReason: "disguised binary",
				Format:        "binary",
				Category:      detector.CategoryBinary,
			},
			wantPath: dispatcher.PathIdentity,
			wantNil:  true,
		},
		{
			name: "Unsupported PDF -> Identity",
			det: detector.DetectionResult{
				Outcome:       detector.OutcomeUnsupported,
				OutcomeReason: "pdf pending codec",
				Format:        "pdf",
				Category:      detector.CategoryDocument,
			},
			wantPath: dispatcher.PathIdentity,
			wantNil:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route := disp.Route(tc.det)
			if route.Path != tc.wantPath {
				t.Fatalf("path got %q, want %q (reason=%s)", route.Path, tc.wantPath, route.Reason)
			}
			if (route.Engine == nil) != tc.wantNil {
				t.Fatalf("engine nil mismatch: got %v, wantNil=%v", route.Engine == nil, tc.wantNil)
			}
		})
	}

	// Verify ResolveEngine resolves all 3 engines + shared generic capability
	for _, name := range []string{"text", "image", "video", "generic"} {
		if eng, ok := disp.ResolveEngine(name); !ok || eng.Name() != name {
			t.Fatalf("ResolveEngine(%q) failed: ok=%v", name, ok)
		}
	}
}

