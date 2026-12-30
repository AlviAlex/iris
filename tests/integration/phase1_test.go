package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"iris/internal/api"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/manifest"
	"iris/internal/storage"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestServer(t *testing.T, maxUploadBytes int64) (*httptest.Server, *storage.LocalStore, *catalog.Store) {
	t.Helper()
	tmp := t.TempDir()

	store, err := storage.NewLocalStore(filepath.Join(tmp, "objects"))
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatalf("catalog.Open: %v", err)
	}
	t.Cleanup(func() { _ = cat.Close() })

	gw := gateway.New(store, cat)
	srv := api.NewServer(gw, maxUploadBytes)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	return ts, store, cat
}

func TestPhase1UploadDownloadByteExact(t *testing.T) {
	ts, _, _ := newTestServer(t, 64<<20)

	original := []byte("IRIS Phase 1 byte-exact preservation test.\r\nBinary tail:\x00\x01\xfe\xff")
	sum := sha256.Sum256(original)
	expectedSHA := hex.EncodeToString(sum[:])

	// Upload via multipart/form-data
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "sample.txt")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := part.Write(original); err != nil {
		t.Fatalf("part.Write: %v", err)
	}
	_ = mw.Close()

	resp, err := http.Post(ts.URL+"/api/v1/objects", mw.FormDataContentType(), &body)
	if err != nil {
		t.Fatalf("POST upload: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201 Created, got %d: %s", resp.StatusCode, string(raw))
	}

	var summary manifest.ObjectSummary
	if err := json.NewDecoder(resp.Body).Decode(&summary); err != nil {
		t.Fatalf("decode upload response: %v", err)
	}

	if summary.ActiveRepresentation == nil {
		t.Fatal("expected active representation")
	}
	if summary.ActiveRepresentation.OriginalSHA256 != expectedSHA {
		t.Fatalf("SHA mismatch: got %s want %s", summary.ActiveRepresentation.OriginalSHA256, expectedSHA)
	}
	if summary.ActiveRepresentation.OriginalSize != int64(len(original)) {
		t.Fatalf("size mismatch: got %d want %d", summary.ActiveRepresentation.OriginalSize, len(original))
	}

	// Download and verify byte-for-byte + SHA-256
	dlResp, err := http.Get(ts.URL + "/api/v1/objects/" + summary.LogicalObject.ID)
	if err != nil {
		t.Fatalf("GET download: %v", err)
	}
	defer dlResp.Body.Close()

	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", dlResp.StatusCode)
	}

	downloaded, err := io.ReadAll(dlResp.Body)
	if err != nil {
		t.Fatalf("read downloaded body: %v", err)
	}

	if len(downloaded) != len(original) {
		t.Fatalf("downloaded length %d != original length %d", len(downloaded), len(original))
	}
	if !bytes.Equal(downloaded, original) {
		t.Fatal("downloaded bytes do not match original bytes")
	}
	dlSum := sha256.Sum256(downloaded)
	if hex.EncodeToString(dlSum[:]) != expectedSHA {
		t.Fatal("downloaded SHA-256 mismatch")
	}

	// Inspect metadata endpoint
	metaResp, err := http.Get(ts.URL + "/api/v1/objects/" + summary.LogicalObject.ID + "/metadata")
	if err != nil {
		t.Fatalf("GET metadata: %v", err)
	}
	defer metaResp.Body.Close()
	if metaResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK metadata, got %d", metaResp.StatusCode)
	}
}

func TestPhase1DuplicateFilenamesAndLogicalKeys(t *testing.T) {
	ts, _, _ := newTestServer(t, 64<<20)

	// Upload same filename twice without explicit logical_key -> both succeed with distinct IDs/keys
	for i := 1; i <= 2; i++ {
		payload := fmt.Sprintf("version %d of invoice.pdf", i)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?filename=invoice.pdf", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/pdf")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("upload %d failed: %v", i, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload %d expected 201, got %d", i, resp.StatusCode)
		}
	}

	// Explicit duplicate logical_key -> 409 Conflict
	req1, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?filename=a.txt&logical_key=tenant/fixed-key", strings.NewReader("first"))
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("explicit key 1: %v", err)
	}
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp1.StatusCode)
	}

	req2, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?filename=a.txt&logical_key=tenant/fixed-key", strings.NewReader("second"))
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("explicit key 2: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for duplicate logical_key, got %d", resp2.StatusCode)
	}
}

func TestPhase1LargeFileStreamingAndMaxSizeLimit(t *testing.T) {
	const maxBytes = 40 << 20 // 40 MiB cap
	ts, _, _ := newTestServer(t, maxBytes)

	// Stream a 32 MiB deterministic pattern without holding 32 MiB in a single upload buffer
	const largeSize = 32 << 20
	expectedHasher := sha256.New()
	pr, pw := io.Pipe()

	go func() {
		chunk := bytes.Repeat([]byte("IRIS-STREAM-BLOCK-0123456789ABCDEF\n"), 1024) // ~35 KiB
		var written int64
		for written < largeSize {
			toWrite := len(chunk)
			if int64(toWrite) > largeSize-written {
				toWrite = int(largeSize - written)
			}
			_, _ = expectedHasher.Write(chunk[:toWrite])
			if _, err := pw.Write(chunk[:toWrite]); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
			written += int64(toWrite)
		}
		_ = pw.Close()
	}()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?filename=large_32m.bin", pr)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/octet-stream")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST large stream: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 201 for 32 MiB stream, got %d: %s", resp.StatusCode, string(raw))
	}

	var summary manifest.ObjectSummary
	if err := json.NewDecoder(resp.Body).Decode(&summary); err != nil {
		t.Fatalf("decode summary: %v", err)
	}
	expectedSHA := hex.EncodeToString(expectedHasher.Sum(nil))
	if summary.ActiveRepresentation.OriginalSize != largeSize || summary.ActiveRepresentation.OriginalSHA256 != expectedSHA {
		t.Fatalf("large file metadata mismatch: size=%d sha=%s wantSize=%d wantSHA=%s",
			summary.ActiveRepresentation.OriginalSize, summary.ActiveRepresentation.OriginalSHA256, largeSize, expectedSHA)
	}

	// Stream download and hash on the fly
	dlResp, err := http.Get(ts.URL + "/api/v1/objects/" + summary.LogicalObject.ID)
	if err != nil {
		t.Fatalf("GET large download: %v", err)
	}
	defer dlResp.Body.Close()

	dlHasher := sha256.New()
	n, err := io.Copy(dlHasher, dlResp.Body)
	if err != nil {
		t.Fatalf("copy large download: %v", err)
	}
	if n != largeSize || hex.EncodeToString(dlHasher.Sum(nil)) != expectedSHA {
		t.Fatalf("large download verification failed: n=%d sha=%s", n, hex.EncodeToString(dlHasher.Sum(nil)))
	}

	// Exceeding maxUploadBytes must return 413 Request Entity Too Large
	tsSmall, _, _ := newTestServer(t, 1024)
	overReq, _ := http.NewRequest(http.MethodPost, tsSmall.URL+"/api/v1/objects?filename=too_big.bin", bytes.NewReader(bytes.Repeat([]byte("A"), 2048)))
	overResp, err := http.DefaultClient.Do(overReq)
	if err != nil {
		t.Fatalf("POST oversized: %v", err)
	}
	overResp.Body.Close()
	if overResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 Request Entity Too Large, got %d", overResp.StatusCode)
	}
}

func TestPhase1DetectsPhysicalCorruptionOnDownload(t *testing.T) {
	tmp := t.TempDir()
	objDir := filepath.Join(tmp, "objects")
	store, err := storage.NewLocalStore(objDir)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	gw := gateway.New(store, cat)
	ctx := context.Background()

	original := []byte("corruption-detection-payload-1234567890")
	summary, err := gw.Upload(ctx, gateway.UploadInput{
		Filename: "critical.dat",
		Body:     bytes.NewReader(original),
	})
	if err != nil {
		t.Fatalf("Upload failed: %v", err)
	}

	// Flip a byte directly on the stored physical object
	physPath := filepath.Join(objDir, filepath.FromSlash(summary.ActiveRepresentation.PhysicalObjectKey))
	raw, err := os.ReadFile(physPath)
	if err != nil {
		t.Fatalf("ReadFile physical object: %v", err)
	}
	raw[0] ^= 0xFF
	if err := os.WriteFile(physPath, raw, 0o644); err != nil {
		t.Fatalf("corrupt physical object: %v", err)
	}

	var out bytes.Buffer
	if _, err := gw.Download(ctx, summary.LogicalObject.ID, &out); err == nil {
		t.Fatal("expected SHA-256 verification error on corrupted object, got nil")
	}
}

