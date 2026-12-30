package manifest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

var (
	ErrMissingHMAC      = errors.New("manifest HMAC signature is missing")
	ErrInvalidHMAC      = errors.New("manifest HMAC signature verification failed")
	ErrInvalidPipeline  = errors.New("invalid manifest transformation pipeline")
)

// ValidatePipeline checks that the ordered transformation pipeline is non-empty,
// has unique stage IDs, and links consecutive stage sizes/formats consistently.
func ValidatePipeline(m Manifest) error {
	if len(m.Pipeline) == 0 {
		return fmt.Errorf("%w: pipeline must contain at least one stage", ErrInvalidPipeline)
	}
	seen := make(map[string]struct{}, len(m.Pipeline))
	for i, st := range m.Pipeline {
		if st.StageID == "" || st.Engine == "" || st.CodecID == "" || st.CodecVersion == "" {
			return fmt.Errorf("%w: stage %d missing required identifiers", ErrInvalidPipeline, i)
		}
		if _, dup := seen[st.StageID]; dup {
			return fmt.Errorf("%w: duplicate stage_id %q", ErrInvalidPipeline, st.StageID)
		}
		seen[st.StageID] = struct{}{}
		if st.InputSize < 0 || st.OutputSize < 0 {
			return fmt.Errorf("%w: stage %s has negative byte count", ErrInvalidPipeline, st.StageID)
		}
		if i > 0 && m.Pipeline[i-1].OutputSize != st.InputSize {
			return fmt.Errorf("%w: stage %s input_size (%d) != prior output_size (%d)",
				ErrInvalidPipeline, st.StageID, st.InputSize, m.Pipeline[i-1].OutputSize)
		}
	}
	if m.Pipeline[0].InputSize != m.OriginalSize {
		return fmt.Errorf("%w: first stage input_size (%d) != manifest original_size (%d)",
			ErrInvalidPipeline, m.Pipeline[0].InputSize, m.OriginalSize)
	}
	last := m.Pipeline[len(m.Pipeline)-1]
	if last.OutputSize != m.StoredSize {
		return fmt.Errorf("%w: final stage output_size (%d) != manifest stored_size (%d)",
			ErrInvalidPipeline, last.OutputSize, m.StoredSize)
	}
	return nil
}

// InverseStages returns a copy of the pipeline stages in exact inverse order (Sn^-1 -> ... -> S1^-1).
func InverseStages(stages []PipelineStage) []PipelineStage {
	inv := make([]PipelineStage, len(stages))
	for i := range stages {
		inv[i] = stages[len(stages)-1-i]
	}
	return inv
}

// SignManifest computes and sets HMACSHA256 over the canonical manifest JSON (with HMACSHA256 cleared).
// Signing keys must remain outside untrusted processing workers.
func SignManifest(m *Manifest, secretKey []byte) error {
	if m == nil {
		return fmt.Errorf("cannot sign nil manifest")
	}
	if len(secretKey) == 0 {
		return fmt.Errorf("manifest HMAC secret key cannot be empty")
	}
	mac, err := computeManifestHMAC(*m, secretKey)
	if err != nil {
		return err
	}
	m.HMACSHA256 = mac
	return nil
}

// VerifyManifest validates the manifest's HMAC-SHA256 signature in constant time.
func VerifyManifest(m Manifest, secretKey []byte) error {
	if len(secretKey) == 0 {
		return fmt.Errorf("manifest HMAC secret key cannot be empty")
	}
	if m.HMACSHA256 == "" {
		return ErrMissingHMAC
	}
	expectedHex, err := computeManifestHMAC(m, secretKey)
	if err != nil {
		return err
	}
	gotBytes, err := hex.DecodeString(m.HMACSHA256)
	if err != nil {
		return ErrInvalidHMAC
	}
	expectedBytes, err := hex.DecodeString(expectedHex)
	if err != nil {
		return err
	}
	if !hmac.Equal(gotBytes, expectedBytes) {
		return ErrInvalidHMAC
	}
	return nil
}

func computeManifestHMAC(m Manifest, secretKey []byte) (string, error) {
	clone := m
	clone.HMACSHA256 = ""
	canonical, err := json.Marshal(clone)
	if err != nil {
		return "", fmt.Errorf("marshal canonical manifest: %w", err)
	}
	mac := hmac.New(sha256.New, secretKey)
	_, _ = mac.Write(canonical)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

