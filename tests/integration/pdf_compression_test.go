package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/storage"
	"path/filepath"
	"strings"
	"testing"
)

func TestPDFTextAndEncryptedPreservation(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	store, err := storage.NewLocalStore(filepath.Join(tmp, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(filepath.Join(tmp, "iris.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	gw := gateway.New(store, cat)

	// 1. Uncompressed / text-rich PDF -> compressed via generic/zstd, exact byte-for-byte download.
	bodyStream := strings.Repeat("BT /F1 12 Tf 72 720 Td (In the beginning IRIS preserves every exact byte.) Tj ET\n", 180)
	textPDF := fmt.Sprintf("%%PDF-1.7\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n2 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%%%EOF\n",
		len(bodyStream), bodyStream)
	origBytes := []byte(textPDF)
	origSum := sha256.Sum256(origBytes)

	res, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "bible_uncompressed.pdf",
		ContentType:  "application/pdf",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(origBytes),
	})
	if err != nil {
		t.Fatalf("Upload PDF: %v", err)
	}
	if res.LogicalObject.DetectedFormat != "pdf" {
		t.Fatalf("expected detected_format=pdf, got %s", res.LogicalObject.DetectedFormat)
	}
	if res.ActiveRepresentation == nil || res.ActiveRepresentation.Engine != "generic" {
		t.Fatalf("expected generic compressed PDF representation, got %+v", res.ActiveRepresentation)
	}
	if res.ActiveRepresentation.StoredSize >= res.ActiveRepresentation.OriginalSize {
		t.Fatalf("expected stored size < original size: %+v", res.ActiveRepresentation)
	}
	if res.ActiveRepresentation.ReconstructedSHA256 != hex.EncodeToString(origSum[:]) {
		t.Fatalf("PDF SHA mismatch")
	}

	var dl bytes.Buffer
	if _, err := gw.Download(ctx, res.LogicalObject.ID, &dl); err != nil {
		t.Fatalf("Download PDF: %v", err)
	}
	if !bytes.Equal(dl.Bytes(), origBytes) {
		t.Fatal("PDF byte-for-byte download mismatch")
	}

	// 2. Encrypted PDF (/Encrypt in dictionary) -> must remain untouched identity representation.
	encPayload := fmt.Sprintf("%%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< /Root 1 0 R /Encrypt 3 0 R >>\n%s\n%%%%EOF\n",
		strings.Repeat("ENCRYPTED_PADDING_DATA_", 120))
	encBytes := []byte(encPayload)
	encRes, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "encrypted.pdf",
		ContentType:  "application/pdf",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(encBytes),
	})
	if err != nil {
		t.Fatalf("Upload encrypted PDF: %v", err)
	}
	if encRes.ActiveRepresentation == nil || encRes.ActiveRepresentation.Engine != "identity" {
		t.Fatalf("expected identity representation for encrypted PDF, got %+v", encRes.ActiveRepresentation)
	}
}

