package integration_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"iris/internal/api"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/manifest"
	"iris/internal/storage"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPhase2TextFormatsByteExactRoundTrip(t *testing.T) {
	ts, _, _ := newTestServer(t, 64<<20)

	cases := []struct {
		name       string
		filename   string
		mime       string
		payload    []byte
		wantFormat string
	}{
		{
			name:       "JSON preserves whitespace and key order",
			filename:   "events.json",
			mime:       "application/json",
			payload:    []byte(strings.Repeat("{\n  \"z_key\" : 1,\r\n  \"a_key\" : \"hello   \" \n}\n", 120)),
			wantFormat: "json",
		},
		{
			name:       "CSV preserves CRLF and trailing spaces",
			filename:   "metrics.csv",
			mime:       "text/csv",
			payload:    []byte("ts,host,cpu\r\n" + strings.Repeat("2026-12-13T19:00:00Z,web-01,12.5 \r\n", 150)),
			wantFormat: "csv",
		},
		{
			name:       "XML preserves formatting",
			filename:   "catalog.xml",
			mime:       "application/xml",
			payload:    []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<root>\n" + strings.Repeat("  <entry id=\"1\">value</entry>\n", 120) + "</root>\n"),
			wantFormat: "xml",
		},
		{
			name:       "LOG preserves lines",
			filename:   "service.log",
			mime:       "text/plain",
			payload:    []byte(strings.Repeat("2026-12-13 19:00:00 INFO [gateway] uploaded object bytes=4096 status=201\n", 150)),
			wantFormat: "log",
		},
		{
			name:       "TXT preserves exact bytes",
			filename:   "readme.txt",
			mime:       "text/plain",
			payload:    []byte(strings.Repeat("IRIS lossless byte-exact text engine test line.\r\n", 150)),
			wantFormat: "txt",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sum := sha256.Sum256(tc.payload)
			expectedSHA := hex.EncodeToString(sum[:])

			req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?mode=sync&filename="+tc.filename, bytes.NewReader(tc.payload))
			req.Header.Set("Content-Type", tc.mime)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("upload failed: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != http.StatusCreated {
				raw, _ := io.ReadAll(resp.Body)
				t.Fatalf("expected 201 Created, got %d: %s", resp.StatusCode, string(raw))
			}

			var summary manifest.ObjectSummary
			if err := json.NewDecoder(resp.Body).Decode(&summary); err != nil {
				t.Fatalf("decode summary: %v", err)
			}

			if summary.LogicalObject.DetectedFormat != tc.wantFormat {
				t.Fatalf("detected format got %q, want %q", summary.LogicalObject.DetectedFormat, tc.wantFormat)
			}
			rep := summary.ActiveRepresentation
			if rep.Engine != "text" || rep.Codec != "zstd" {
				t.Fatalf("expected text/zstd active representation, got %s/%s", rep.Engine, rep.Codec)
			}
			if rep.StoredSize >= rep.OriginalSize {
				t.Fatalf("expected compressed size < original size (%d >= %d)", rep.StoredSize, rep.OriginalSize)
			}
			if rep.ReconstructedSHA256 != expectedSHA {
				t.Fatalf("reconstructed SHA mismatch: got %s, want %s", rep.ReconstructedSHA256, expectedSHA)
			}

			// Verify both identity (superseded) and zstd (active) representations exist in metadata
			metaResp, err := http.Get(ts.URL + "/api/v1/objects/" + summary.LogicalObject.ID + "/metadata")
			if err != nil {
				t.Fatalf("GET metadata: %v", err)
			}
			defer metaResp.Body.Close()
			var detail gateway.ObjectDetail
			if err := json.NewDecoder(metaResp.Body).Decode(&detail); err != nil {
				t.Fatalf("decode metadata: %v", err)
			}
			if len(detail.Representations) != 2 {
				t.Fatalf("expected 2 representations (active zstd + superseded identity), got %d", len(detail.Representations))
			}

			// Download and verify exact byte-for-byte identity
			dlResp, err := http.Get(ts.URL + "/api/v1/objects/" + summary.LogicalObject.ID)
			if err != nil {
				t.Fatalf("GET download: %v", err)
			}
			defer dlResp.Body.Close()

			got, err := io.ReadAll(dlResp.Body)
			if err != nil {
				t.Fatalf("read download: %v", err)
			}
			if !bytes.Equal(got, tc.payload) {
				t.Fatalf("downloaded bytes differ from original %s", tc.filename)
			}
		})
	}
}

func TestPhase2RejectsLargerCandidatesAndRetainsIdentityForPreCompressed(t *testing.T) {
	ts, _, _ := newTestServer(t, 64<<20)

	// 1. Tiny text file where Zstd header makes candidate >= original
	tiny := []byte("hi\n")
	reqTiny, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?filename=tiny.txt", bytes.NewReader(tiny))
	respTiny, err := http.DefaultClient.Do(reqTiny)
	if err != nil {
		t.Fatalf("upload tiny: %v", err)
	}
	defer respTiny.Body.Close()

	var tinySummary manifest.ObjectSummary
	_ = json.NewDecoder(respTiny.Body).Decode(&tinySummary)
	if tinySummary.ActiveRepresentation.Engine != "identity" || tinySummary.ActiveRepresentation.Codec != "none" {
		t.Fatalf("expected identity fallback for tiny text, got %s/%s", tinySummary.ActiveRepresentation.Engine, tinySummary.ActiveRepresentation.Codec)
	}

	// 2. Pre-compressed PDF keeps identity
	randomBody := make([]byte, 4096)
	_, _ = rand.Read(randomBody)
	pdf := append([]byte("%PDF-1.7\n"), randomBody...)
	reqPDF, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects?filename=book.pdf", bytes.NewReader(pdf))
	respPDF, err := http.DefaultClient.Do(reqPDF)
	if err != nil {
		t.Fatalf("upload pdf: %v", err)
	}
	defer respPDF.Body.Close()

	var pdfSummary manifest.ObjectSummary
	_ = json.NewDecoder(respPDF.Body).Decode(&pdfSummary)
	if pdfSummary.LogicalObject.DetectedFormat != "pdf" {
		t.Fatalf("expected pdf format, got %q", pdfSummary.LogicalObject.DetectedFormat)
	}
	if pdfSummary.ActiveRepresentation.Engine != "identity" {
		t.Fatalf("expected identity representation for PDF, got %s", pdfSummary.ActiveRepresentation.Engine)
	}

	// Calling /optimize explicitly on PDF cleanly rejects without error
	optReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/objects/"+pdfSummary.LogicalObject.ID+"/optimize?level=best", nil)
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil {
		t.Fatalf("optimize pdf: %v", err)
	}
	defer optResp.Body.Close()
	var optRes gateway.OptimizationResult
	_ = json.NewDecoder(optResp.Body).Decode(&optRes)
	if optRes.Activated {
		t.Fatal("expected PDF optimization to remain unactivated")
	}
}

func TestPhase2MultipleLevelsAndCorruptCandidateRecovery(t *testing.T) {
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
	srv := api.NewServer(gw, 64<<20)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx := context.Background()
	original := []byte(strings.Repeat("col1,col2,col3\nalpha,beta,gamma\n", 300))

	// Upload without immediate optimization, then test multiple levels
	summary, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:      "table.csv",
		OptimizeLevel: "none",
		Body:          bytes.NewReader(original),
	})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if summary.ActiveRepresentation.Engine != "identity" {
		t.Fatalf("expected initial identity representation, got %s", summary.ActiveRepresentation.Engine)
	}

	for _, lvl := range []string{"fast", "best"} {
		res, err := gw.OptimizeText(ctx, summary.LogicalObject.ID, lvl)
		if err != nil {
			t.Fatalf("OptimizeText(%s): %v", lvl, err)
		}
		if !res.Activated {
			t.Fatalf("expected level %s to activate", lvl)
		}
		if res.ObjectSummary.ActiveRepresentation.EncoderParameters["level"] != lvl {
			t.Fatalf("expected recorded level %q, got %q", lvl, res.ObjectSummary.ActiveRepresentation.EncoderParameters["level"])
		}
	}

	// Corrupt the active zstd physical object on disk -> download MUST fail verification
	detail, err := gw.GetMetadata(ctx, summary.LogicalObject.ID)
	if err != nil {
		t.Fatal(err)
	}
	zstPath := filepath.Join(objDir, filepath.FromSlash(detail.ActiveRepresentation.PhysicalObjectKey))
	rawZst, err := os.ReadFile(zstPath)
	if err != nil {
		t.Fatal(err)
	}
	rawZst[len(rawZst)/2] ^= 0xFF
	if err := os.WriteFile(zstPath, rawZst, 0o644); err != nil {
		t.Fatal(err)
	}

	var badOut bytes.Buffer
	if _, err := gw.Download(ctx, summary.LogicalObject.ID, &badOut); err == nil {
		t.Fatal("expected error when downloading corrupted zstd representation")
	}

	// Original identity physical object must still exist and match original bytes
	var identityKey string
	for _, r := range detail.Representations {
		if r.Engine == "identity" {
			identityKey = r.PhysicalObjectKey
		}
	}
	if identityKey == "" {
		t.Fatal("missing preserved identity representation")
	}
	rc, _, err := store.GetStream(ctx, identityKey)
	if err != nil {
		t.Fatalf("identity GetStream: %v", err)
	}
	origRead, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(origRead, original) {
		t.Fatal("preserved identity representation does not match original")
	}
}

