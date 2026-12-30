package integrity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"iris/internal/storage"
	"time"
)

// VerificationEvidence records authoritative cryptographic proof of stored and reconstructed payloads.
type VerificationEvidence struct {
	StoredSize          int64     `json:"stored_size"`
	StoredSHA256        string    `json:"stored_sha256"`
	ReconstructedSize   int64     `json:"reconstructed_size"`
	ReconstructedSHA256 string    `json:"reconstructed_sha256"`
	VerifiedAt          time.Time `json:"verified_at"`
}

// DecodeFunc executes an inverse transformation pipeline from src into dst.
type DecodeFunc func(ctx context.Context, src io.Reader, dst io.Writer) error

// Service is the authoritative Shared Integrity Service responsible for hashing,
// post-write read-back verification, candidate verification, and retrieval verification.
type Service struct{}

// NewService creates a Shared Integrity Service instance.
func NewService() *Service {
	return &Service{}
}

// NewUUID generates a random RFC 4122 version 4 UUID string.
func NewUUID() (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return "", fmt.Errorf("failed generating uuid: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// CountingHasher wraps an io.Reader to compute SHA-256 and exact byte count in one streaming pass.
type CountingHasher struct {
	r     io.Reader
	hash  hash.Hash
	bytes int64
}

// NewCountingHasher creates a streaming SHA-256 and byte-counting reader wrapper.
func NewCountingHasher(r io.Reader) *CountingHasher {
	return &CountingHasher{
		r:    r,
		hash: sha256.New(),
	}
}

func (c *CountingHasher) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.bytes += int64(n)
		_, _ = c.hash.Write(p[:n])
	}
	return n, err
}

// BytesRead returns the total number of bytes observed so far.
func (c *CountingHasher) BytesRead() int64 {
	return c.bytes
}

// SumHex returns the lowercase hexadecimal SHA-256 digest of all bytes read so far.
func (c *CountingHasher) SumHex() string {
	return hex.EncodeToString(c.hash.Sum(nil))
}

// VerifyCopy copies src to dst while verifying exact expected byte size and SHA-256 digest.
func VerifyCopy(dst io.Writer, src io.Reader, expectedSize int64, expectedSHA256 string) (int64, string, error) {
	h := sha256.New()
	mw := io.MultiWriter(dst, h)

	n, err := io.Copy(mw, src)
	if err != nil {
		return n, "", fmt.Errorf("stream copy failed: %w", err)
	}

	gotSHA := hex.EncodeToString(h.Sum(nil))

	if expectedSize >= 0 && n != expectedSize {
		return n, gotSHA, fmt.Errorf("byte length mismatch: expected %d bytes, got %d bytes", expectedSize, n)
	}
	if expectedSHA256 != "" && gotSHA != expectedSHA256 {
		return n, gotSHA, fmt.Errorf("SHA-256 mismatch: expected %s, got %s", expectedSHA256, gotSHA)
	}

	return n, gotSHA, nil
}

// VerifyStoredObject reads back a newly written physical object in a streaming O(1)-RAM pass
// and verifies its exact stored byte length and SHA-256 digest.
func (s *Service) VerifyStoredObject(ctx context.Context, store storage.ObjectStore, key string, expectedSize int64, expectedSHA256 string) (VerificationEvidence, error) {
	rc, info, err := store.GetStream(ctx, key)
	if err != nil {
		return VerificationEvidence{}, fmt.Errorf("read back stored object %q: %w", key, err)
	}
	defer rc.Close()

	if info.Size != expectedSize {
		return VerificationEvidence{}, fmt.Errorf("stored stat size mismatch for %q: got %d, expected %d", key, info.Size, expectedSize)
	}

	n, gotSHA, err := VerifyCopy(io.Discard, rc, expectedSize, expectedSHA256)
	if err != nil {
		return VerificationEvidence{}, fmt.Errorf("verify stored object %q: %w", key, err)
	}

	return VerificationEvidence{
		StoredSize:          n,
		StoredSHA256:        gotSHA,
		ReconstructedSize:   n,
		ReconstructedSHA256: gotSHA,
		VerifiedAt:          time.Now().UTC(),
	}, nil
}

// VerifyCandidate reads back a stored candidate object, checks its stored size and SHA-256,
// executes decodeFn to reconstruct the original bytes, and verifies exact original length and SHA-256.
func (s *Service) VerifyCandidate(
	ctx context.Context,
	store storage.ObjectStore,
	physicalKey string,
	expectedStoredSize int64,
	expectedStoredSHA string,
	expectedOrigSize int64,
	expectedOrigSHA string,
	decodeFn DecodeFunc,
) (VerificationEvidence, error) {
	rc, info, err := store.GetStream(ctx, physicalKey)
	if err != nil {
		return VerificationEvidence{}, fmt.Errorf("read back candidate %q: %w", physicalKey, err)
	}
	defer rc.Close()

	if info.Size != expectedStoredSize {
		return VerificationEvidence{}, fmt.Errorf("stored size mismatch on read-back: got %d, expected %d", info.Size, expectedStoredSize)
	}

	storedHasher := NewCountingHasher(rc)
	outHash := sha256.New()
	cw := &countingWriter{w: outHash}

	if err := decodeFn(ctx, storedHasher, cw); err != nil {
		return VerificationEvidence{}, fmt.Errorf("candidate inverse decode failed: %w", err)
	}

	if _, err := io.Copy(io.Discard, storedHasher); err != nil {
		return VerificationEvidence{}, fmt.Errorf("drain stored candidate stream: %w", err)
	}
	if storedHasher.BytesRead() != expectedStoredSize {
		return VerificationEvidence{}, fmt.Errorf("stored stream byte count mismatch: read %d, expected %d", storedHasher.BytesRead(), expectedStoredSize)
	}
	gotStoredSHA := storedHasher.SumHex()
	if gotStoredSHA != expectedStoredSHA {
		return VerificationEvidence{}, fmt.Errorf("stored candidate SHA-256 mismatch: got %s, expected %s", gotStoredSHA, expectedStoredSHA)
	}
	if cw.n != expectedOrigSize {
		return VerificationEvidence{}, fmt.Errorf("reconstructed size mismatch: got %d, expected %d", cw.n, expectedOrigSize)
	}
	gotOrigSHA := hex.EncodeToString(outHash.Sum(nil))
	if gotOrigSHA != expectedOrigSHA {
		return VerificationEvidence{}, fmt.Errorf("reconstructed SHA-256 mismatch: got %s, expected %s", gotOrigSHA, expectedOrigSHA)
	}

	return VerificationEvidence{
		StoredSize:          storedHasher.BytesRead(),
		StoredSHA256:        gotStoredSHA,
		ReconstructedSize:   cw.n,
		ReconstructedSHA256: gotOrigSHA,
		VerifiedAt:          time.Now().UTC(),
	}, nil
}

// NewVerifyingReader wraps rc so that reaching EOF enforces exact expected byte count and SHA-256.
func (s *Service) NewVerifyingReader(rc io.ReadCloser, expectedSize int64, expectedSHA256 string, cancel context.CancelFunc) io.ReadCloser {
	return &verifyingReadCloser{
		rc:             rc,
		cancel:         cancel,
		hasher:         sha256.New(),
		expectedSize:   expectedSize,
		expectedSHA256: expectedSHA256,
	}
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

type verifyingReadCloser struct {
	rc             io.ReadCloser
	cancel         context.CancelFunc
	hasher         hash.Hash
	bytesRead      int64
	expectedSize   int64
	expectedSHA256 string
	verified       bool
}

func (v *verifyingReadCloser) Read(p []byte) (int, error) {
	n, err := v.rc.Read(p)
	if n > 0 {
		v.bytesRead += int64(n)
		_, _ = v.hasher.Write(p[:n])
	}
	if err == io.EOF && !v.verified {
		v.verified = true
		if v.bytesRead != v.expectedSize {
			return n, fmt.Errorf("integrity failure: expected %d bytes, got %d bytes", v.expectedSize, v.bytesRead)
		}
		gotSHA := hex.EncodeToString(v.hasher.Sum(nil))
		if v.expectedSHA256 != "" && gotSHA != v.expectedSHA256 {
			return n, fmt.Errorf("integrity failure: SHA-256 expected %s, got %s", v.expectedSHA256, gotSHA)
		}
	}
	return n, err
}

func (v *verifyingReadCloser) Close() error {
	if v.cancel != nil {
		v.cancel()
	}
	return v.rc.Close()
}
