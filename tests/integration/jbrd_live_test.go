//go:build jbrd

package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	stdimg "image"
	"image/color"
	stdjpeg "image/jpeg"
	"iris/internal/catalog"
	"iris/internal/compression/generic"
	imgengine "iris/internal/engines/image"
	"iris/internal/gateway"
	"iris/internal/storage"
	"path/filepath"
	"testing"
)

// Run with: go test -tags=jbrd -count=1 -v ./tests/integration -run TestM8LiveJBRDEndToEnd
func TestM8LiveJBRDEndToEnd(t *testing.T) {
	paths := imgengine.ProbeJBRDBinaries()
	if !paths.Available() {
		t.Fatalf("cjxl/djxl not found via ProbeJBRDBinaries()")
	}
	t.Logf("using cjxl=%s djxl=%s", paths.CJXL, paths.DJXL)

	// Build a realistic 512x512 RGB photo-like JPEG with EXIF APP1 metadata.
	const w, h = 512, 512
	im := stdimg.NewRGBA(stdimg.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r := uint8((x*255)/w + ((x^y)&15))
			g := uint8((y*255)/h + (((x*3)^y)&15))
			b := uint8(((x+y)*127)/(w+h) + ((x*y)&31))
			im.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	var enc bytes.Buffer
	if err := stdjpeg.Encode(&enc, im, &stdjpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	raw := enc.Bytes()

	var withMeta bytes.Buffer
	withMeta.Write(raw[:2]) // FF D8
	exifBody := append([]byte("Exif\x00\x00"), bytes.Repeat([]byte("IRIS-LIVE-JBRD-EXIF"), 20)...)
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(exifBody)+2))
	withMeta.Write([]byte{0xFF, 0xE1})
	withMeta.Write(lenBuf[:])
	withMeta.Write(exifBody)
	withMeta.Write(raw[2:])

	orig := withMeta.Bytes()
	origSum := sha256.Sum256(orig)
	origHex := hex.EncodeToString(origSum[:])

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
	res, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "photo_exif.jpg",
		ContentType:  "image/jpeg",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(orig),
	})
	if err != nil {
		t.Fatalf("Upload JPEG: %v", err)
	}
	if res.ActiveRepresentation == nil {
		t.Fatal("nil ActiveRepresentation")
	}
	rep := res.ActiveRepresentation
	t.Logf("JBRD result: engine=%s codec=%s orig=%d stored=%d saved=%d (%.1f%%)",
		rep.Engine, rep.Codec, rep.OriginalSize, rep.StoredSize,
		rep.OriginalSize-rep.StoredSize, float64(rep.OriginalSize-rep.StoredSize)*100/float64(rep.OriginalSize))

	if rep.Engine != "image" || rep.Codec != imgengine.CodecJXLJBRD {
		t.Fatalf("expected active engine=image codec=jxl-jbrd, got engine=%s codec=%s", rep.Engine, rep.Codec)
	}
	if rep.StoredSize >= rep.OriginalSize {
		t.Fatalf("expected JBRD stored size < original size: orig=%d stored=%d", rep.OriginalSize, rep.StoredSize)
	}
	if rep.ReconstructedSHA256 != origHex {
		t.Fatalf("SHA-256 mismatch: want %s got %s", origHex, rep.ReconstructedSHA256)
	}

	var dl bytes.Buffer
	if _, err := gw.Download(ctx, res.LogicalObject.ID, &dl); err != nil {
		t.Fatalf("Download JPEG: %v", err)
	}
	if !bytes.Equal(dl.Bytes(), orig) {
		t.Fatalf("byte-for-byte mismatch after JBRD download: orig=%d dl=%d", len(orig), dl.Len())
	}

	// Unsupported/malformed JPEG variant (4-comp CMYK header without real scan) must safely retain identity instead of failing Upload.
	badVariant := append([]byte{0xFF, 0xD8, 0xFF, 0xC0, 0x00, 0x11, 8, 0, 16, 0, 16, 4, 1, 0x11, 0, 2, 0x11, 1, 3, 0x11, 1, 4, 0x11, 1},
		[]byte{0xFF, 0xDA, 0x00, 0x08, 1, 1, 0, 0, 63, 0, 0x00, 0xFF, 0xD9}...)
	cmykRes, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "cmyk_unsupported.jpg",
		ContentType:  "image/jpeg",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(badVariant),
	})
	if err != nil {
		t.Fatalf("expected safe identity fallback on unsupported JPEG variant, got err: %v", err)
	}
	if cmykRes.ActiveRepresentation == nil || cmykRes.ActiveRepresentation.Engine != "identity" {
		t.Fatalf("expected identity fallback for unsupported JPEG variant, got %+v", cmykRes.ActiveRepresentation)
	}
}

func TestPDFPartitionWithEmbeddedJPEGEndToEnd(t *testing.T) {
	paths := imgengine.ProbeJBRDBinaries()
	if !paths.Available() {
		t.Fatalf("cjxl/djxl not found via ProbeJBRDBinaries()")
	}

	// Build a realistic 512x512 RGB JPEG embedded verbatim as /Filter /DCTDecode inside a PDF stream.
	const w, h = 512, 512
	im := stdimg.NewRGBA(stdimg.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			im.SetRGBA(x, y, color.RGBA{
				R: uint8((x*255)/w + ((x^y)&15)),
				G: uint8((y*255)/h + (((x*3)^y)&15)),
				B: uint8(((x+y)*127)/(w+h) + ((x*y)&31)),
				A: 255,
			})
		}
	}
	var jpgBuf bytes.Buffer
	if err := stdjpeg.Encode(&jpgBuf, im, &stdjpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	jpgBytes := jpgBuf.Bytes()

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.7\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n")
	pdf.WriteString(fmt.Sprintf("4 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n", w, h, len(jpgBytes)))
	pdf.Write(jpgBytes)
	pdf.WriteString("\nendstream\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%EOF\n")

	orig := pdf.Bytes()
	origSum := sha256.Sum256(orig)
	origHex := hex.EncodeToString(origSum[:])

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
	res, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "scanned_page.pdf",
		ContentType:  "application/pdf",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(orig),
	})
	if err != nil {
		t.Fatalf("Upload scanned PDF: %v", err)
	}
	rep := res.ActiveRepresentation
	t.Logf("PDF partition result: engine=%s codec=%s orig=%d stored=%d saved=%d (%.1f%%)",
		rep.Engine, rep.Codec, rep.OriginalSize, rep.StoredSize,
		rep.OriginalSize-rep.StoredSize, float64(rep.OriginalSize-rep.StoredSize)*100/float64(rep.OriginalSize))

	if rep.Engine != generic.CapabilityName || rep.Codec != generic.CodecPDFPartition {
		t.Fatalf("expected generic/pdf-partition active representation, got %s/%s", rep.Engine, rep.Codec)
	}
	if rep.StoredSize >= rep.OriginalSize {
		t.Fatalf("expected stored size < orig size: %d >= %d", rep.StoredSize, rep.OriginalSize)
	}
	if rep.ReconstructedSHA256 != origHex {
		t.Fatalf("SHA mismatch: want %s got %s", origHex, rep.ReconstructedSHA256)
	}

	var dl bytes.Buffer
	if _, err := gw.Download(ctx, res.LogicalObject.ID, &dl); err != nil {
		t.Fatalf("Download scanned PDF: %v", err)
	}
	if !bytes.Equal(dl.Bytes(), orig) {
		t.Fatalf("scanned PDF exact-byte download mismatch: orig=%d dl=%d", len(orig), dl.Len())
	}
}
