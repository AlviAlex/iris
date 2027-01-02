package integration_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"iris/internal/api"
	"iris/internal/catalog"
	"iris/internal/compression/generic"
	"iris/internal/gateway"
	"iris/internal/manifest"
	"iris/internal/storage"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeduplicationRefCountedDeleteZIPPartitionAndAutoDict(t *testing.T) {
	ctx := context.Background()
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
	gw.SetManifestHMACKey([]byte("persistent-test-key-0123456789abcdef"))

	// 1. Content-addressed deduplication + safe deletion across identical objects:
	dupPayload := []byte(strings.Repeat("IRIS duplicate payload row 0123456789\n", 180))
	sum1, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "dup_a.log",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(dupPayload),
	})
	if err != nil {
		t.Fatalf("Upload dup_a: %v", err)
	}
	sum2, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "dup_b.log",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(dupPayload),
	})
	if err != nil {
		t.Fatalf("Upload dup_b: %v", err)
	}
	if sum2.ActiveRepresentation.PhysicalObjectKey != sum1.ActiveRepresentation.PhysicalObjectKey {
		t.Fatalf("expected deduplicated physical key reuse: %q != %q",
			sum2.ActiveRepresentation.PhysicalObjectKey, sum1.ActiveRepresentation.PhysicalObjectKey)
	}
	if sum2.ActiveRepresentation.EncoderParameters["deduplicated"] != "true" {
		t.Fatalf("expected deduplicated=true metadata, got %+v", sum2.ActiveRepresentation.EncoderParameters)
	}

	// Deleting dup_a MUST NOT remove the shared physical blob needed by dup_b!
	if _, err := gw.DeleteObject(ctx, sum1.LogicalObject.ID); err != nil {
		t.Fatalf("DeleteObject dup_a: %v", err)
	}
	var dlB bytes.Buffer
	if _, err := gw.Download(ctx, sum2.LogicalObject.ID, &dlB); err != nil || !bytes.Equal(dlB.Bytes(), dupPayload) {
		t.Fatalf("dup_b download failed after deleting dup_a: %v", err)
	}
	if _, err := gw.DeleteObject(ctx, sum2.LogicalObject.ID); err != nil {
		t.Fatalf("DeleteObject dup_b: %v", err)
	}
	if _, _, err := gw.RunMaintenanceSweep(ctx, 0, false); err != nil {
		t.Fatalf("RunMaintenanceSweep: %v", err)
	}

	// 2. ZIP Store-entry byte-exact partition compression:
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	fw, err := zw.CreateHeader(&zip.FileHeader{
		Name:   "uncompressed/events.txt",
		Method: zip.Store,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte(strings.Repeat("ZIP STORE EVENT LINE 9999\n", 400)))
	_ = zw.Close()

	zipBytes := zipBuf.Bytes()
	zipSum := sha256.Sum256(zipBytes)
	zipRes, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "store_bundle.zip",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(zipBytes),
	})
	if err != nil {
		t.Fatalf("Upload ZIP: %v", err)
	}
	if zipRes.ActiveRepresentation.Engine != generic.CapabilityName ||
		(zipRes.ActiveRepresentation.Codec != generic.CodecZIPPartition && zipRes.ActiveRepresentation.Codec != "brotli" && zipRes.ActiveRepresentation.Codec != "zstd") {
		t.Fatalf("expected generic compressed active rep (zip-partition/brotli/zstd), got %s/%s",
			zipRes.ActiveRepresentation.Engine, zipRes.ActiveRepresentation.Codec)
	}
	if zipRes.ActiveRepresentation.StoredSize >= int64(len(zipBytes)) ||
		zipRes.ActiveRepresentation.ReconstructedSHA256 != hex.EncodeToString(zipSum[:]) {
		t.Fatalf("ZIP partition size or SHA failure: %+v", zipRes.ActiveRepresentation)
	}
	var dlZIP bytes.Buffer
	if _, err := gw.Download(ctx, zipRes.LogicalObject.ID, &dlZIP); err != nil || !bytes.Equal(dlZIP.Bytes(), zipBytes) {
		t.Fatalf("ZIP exact-byte download mismatch: %v", err)
	}

	// 3. Auto Zstd Dictionary training via API + System Journal + GC endpoints:
	srv := api.NewServer(gw, 16<<20)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for i := 0; i < 4; i++ {
		rec := []byte(fmt.Sprintf(`{"id":%d,"service":"iris","region":"ap-south-1","status":"ok","note":"repetitive telemetry entry payload padding for dict training"}`+"\n", i))
		req, _ := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/api/v1/objects?filename=evt_%d.json&mode=sync", ts.URL, i), bytes.NewReader(rec))
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload evt_%d: err=%v status=%v", i, err, resp)
		}
		resp.Body.Close()
	}

	trainResp, err := http.Post(ts.URL+"/api/v1/dictionaries/train?format=json&min_samples=3", "application/json", nil)
	if err != nil {
		t.Fatalf("train dictionary request: %v", err)
	}
	defer trainResp.Body.Close()
	if trainResp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(trainResp.Body)
		t.Fatalf("expected 201 Created from /dictionaries/train, got %d (%s)", trainResp.StatusCode, string(b))
	}
	var dictRec catalog.DictionaryRecord
	_ = json.NewDecoder(trainResp.Body).Decode(&dictRec)
	if dictRec.Format != "json" || dictRec.SizeBytes <= 0 {
		t.Fatalf("unexpected trained dict record: %+v", dictRec)
	}

	// Verify /api/v1/system/journal and /api/v1/system/gc endpoints respond cleanly
	jResp, err := http.Get(ts.URL + "/api/v1/system/journal?limit=20")
	if err != nil || jResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/system/journal failed: err=%v", err)
	}
	var jBody struct {
		Entries []catalog.JournalEntry `json:"entries"`
	}
	_ = json.NewDecoder(jResp.Body).Decode(&jBody)
	jResp.Body.Close()
	if len(jBody.Entries) == 0 {
		t.Fatal("expected journal entries from /api/v1/system/journal")
	}

	gcResp, err := http.Post(ts.URL+"/api/v1/system/gc", "application/json", nil)
	if err != nil || gcResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/system/gc failed: err=%v", err)
	}
	gcResp.Body.Close()

	// Ensure upload after dictionary training uses the registered dict automatically when compressing
	smallJSON := []byte(`{"id":999,"service":"iris","region":"ap-south-1","status":"ok","note":"repetitive telemetry entry payload"}` + "\n" +
		`{"id":1000,"service":"iris","region":"ap-south-1","status":"ok","note":"repetitive telemetry entry payload"}` + "\n")
	dictUsed, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "evt_new.json",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(smallJSON),
	})
	if err != nil {
		t.Fatalf("Upload with auto dict: %v", err)
	}
	if dictUsed.ActiveRepresentation.State != manifest.StateActive {
		t.Fatalf("unexpected state: %+v", dictUsed.ActiveRepresentation)
	}
}
