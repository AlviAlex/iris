package manifest_test

import (
	"errors"
	"iris/internal/manifest"
	"testing"
	"time"
)

func TestManifestPipelineAndHMACVerification(t *testing.T) {
	key := []byte("test-manifest-hmac-secret-key-0123456789")
	m := manifest.Manifest{
		SchemaVersion:       "2.0",
		RepresentationID:    "rep-1",
		LogicalObjectID:     "obj-1",
		LogicalKey:          "logs/app.log",
		OriginalFilename:    "app.log",
		ContentType:         "text/plain",
		Engine:              "text",
		Codec:               "zstd",
		CodecVersion:        "klauspost/compress-v1.19.2",
		OriginalSize:        1000,
		StoredSize:          200,
		OriginalSHA256:      "origsha",
		StoredSHA256:        "storedsha",
		ReconstructedSHA256: "origsha",
		PhysicalObjectKey:   "objects/obj-1/rep-1/zstd.bin",
		Pipeline: []manifest.PipelineStage{
			{
				StageID:              "S1",
				Engine:               "text",
				TransformationID:     "utf8-pre",
				CodecID:              "identity",
				CodecVersion:         "1",
				InputFormat:          "log",
				OutputFormat:         "log",
				InputSize:            1000,
				OutputSize:           1000,
				DecoderRequirements:  "none",
				VersionCompatibility: "1.0",
			},
			{
				StageID:              "S2",
				Engine:               "text",
				TransformationID:     "zstd-compress",
				CodecID:              "zstd",
				CodecVersion:         "klauspost/compress-v1.19.2",
				EncoderSettings:      map[string]string{"level": "default"},
				InputFormat:          "log",
				OutputFormat:         "zstd",
				InputSize:            1000,
				OutputSize:           200,
				DecoderRequirements:  "zstd>=1.5",
				VersionCompatibility: "1.0",
			},
		},
		CreatedAt: time.Now().UTC(),
	}

	if err := manifest.ValidatePipeline(m); err != nil {
		t.Fatalf("ValidatePipeline: %v", err)
	}
	inv := manifest.InverseStages(m.Pipeline)
	if len(inv) != 2 || inv[0].StageID != "S2" || inv[1].StageID != "S1" {
		t.Fatalf("unexpected inverse stage order: %+v", inv)
	}

	if err := manifest.SignManifest(&m, key); err != nil {
		t.Fatalf("SignManifest: %v", err)
	}
	if err := manifest.VerifyManifest(m, key); err != nil {
		t.Fatalf("VerifyManifest: %v", err)
	}

	// Tampering with stored size must invalidate HMAC
	tampered := m
	tampered.StoredSize = 201
	if err := manifest.VerifyManifest(tampered, key); !errors.Is(err, manifest.ErrInvalidHMAC) {
		t.Fatalf("expected ErrInvalidHMAC on tampered manifest, got %v", err)
	}

	// Wrong key must fail
	if err := manifest.VerifyManifest(m, []byte("wrong-key")); !errors.Is(err, manifest.ErrInvalidHMAC) {
		t.Fatalf("expected ErrInvalidHMAC with wrong key, got %v", err)
	}

	// Broken pipeline size link must fail ValidatePipeline
	badPipe := m
	badPipe.Pipeline = append([]manifest.PipelineStage(nil), m.Pipeline...)
	badPipe.Pipeline[1].InputSize = 999
	if err := manifest.ValidatePipeline(badPipe); !errors.Is(err, manifest.ErrInvalidPipeline) {
		t.Fatalf("expected ErrInvalidPipeline on mismatched stage sizes, got %v", err)
	}
}

