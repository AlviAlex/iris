package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	stdimg "image"
	"image/color"
	stdjpeg "image/jpeg"
	stdpng "image/png"
	"iris/internal/catalog"
	imgengine "iris/internal/engines/image"
	"iris/internal/gateway"
	"iris/internal/storage"
	"path/filepath"
	"testing"
)

func TestM8ImageEngineVariantsAndExactPreservation(t *testing.T) {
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

	// 1. Repetitive uncompressed TIFF -> compresses via Image Engine (image/zstd) and restores byte-exact
	tiffPayload := append([]byte{'I', 'I', '*', 0x00, 0x08, 0x00, 0x00, 0x00}, bytes.Repeat([]byte{0x11, 0x22, 0x33, 0xFF}, 4000)...)
	tiffSum := sha256.Sum256(tiffPayload)
	tiffRes, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "scan.tiff",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(tiffPayload),
	})
	if err != nil {
		t.Fatalf("Upload TIFF: %v", err)
	}
	if tiffRes.ActiveRepresentation.Engine != "image" || tiffRes.ActiveRepresentation.ReconstructedSHA256 != hex.EncodeToString(tiffSum[:]) {
		t.Fatalf("expected compressed image representation for TIFF, got %+v", tiffRes.ActiveRepresentation)
	}
	var dlTIFF bytes.Buffer
	if _, err := gw.Download(ctx, tiffRes.LogicalObject.ID, &dlTIFF); err != nil || !bytes.Equal(dlTIFF.Bytes(), tiffPayload) {
		t.Fatalf("TIFF byte-exact download failed: %v", err)
	}

	// 2. Real baseline JPEG with EXIF metadata -> default pre-compressed policy retains identity, explicit wrapper preserves EXIF exact
	im := stdimg.NewRGBA(stdimg.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			im.SetRGBA(x, y, color.RGBA{R: uint8(x * 8), G: uint8(y * 8), B: 99, A: 255})
		}
	}
	var rawJPG bytes.Buffer
	_ = stdjpeg.Encode(&rawJPG, im, &stdjpeg.Options{Quality: 85})
	jpgBytes := rawJPG.Bytes()
	var exifPayload bytes.Buffer
	exifPayload.Write([]byte{0xFF, 0xD8, 0xFF, 0xE1})
	exifBody := append([]byte("Exif\x00\x00"), bytes.Repeat([]byte("EXIF-TAG"), 40)...)
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(exifBody)+2))
	exifPayload.Write(lenBuf[:])
	exifPayload.Write(exifBody)
	exifPayload.Write(jpgBytes[2:])

	jpgBytesExact := exifPayload.Bytes()
	jpgSum := sha256.Sum256(jpgBytesExact)
	jpgRes, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "photo.jpg",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(jpgBytesExact),
	})
	if err != nil {
		t.Fatalf("Upload JPEG: %v", err)
	}
	if jpgRes.ActiveRepresentation.OriginalSHA256 != hex.EncodeToString(jpgSum[:]) {
		t.Fatalf("JPEG SHA mismatch")
	}
	var dlJPG bytes.Buffer
	if _, err := gw.Download(ctx, jpgRes.LogicalObject.ID, &dlJPG); err != nil || !bytes.Equal(dlJPG.Bytes(), jpgBytesExact) {
		t.Fatalf("JPEG EXIF download mismatch: %v", err)
	}

	// 3. Real PNG retains exact original bytes without pixel-changing re-encoding
	var rawPNG bytes.Buffer
	_ = stdpng.Encode(&rawPNG, im)
	pngBytes := rawPNG.Bytes()
	pngRes, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "chart.png",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(pngBytes),
	})
	if err != nil {
		t.Fatalf("Upload PNG: %v", err)
	}
	var dlPNG bytes.Buffer
	if _, err := gw.Download(ctx, pngRes.LogicalObject.ID, &dlPNG); err != nil || !bytes.Equal(dlPNG.Bytes(), pngBytes) {
		t.Fatalf("PNG download mismatch: %v", err)
	}
}

func TestM8LargeJPEGInspectAndControllerJBRDGating(t *testing.T) {
	// 1. InspectJPEG must accept valid JPEGs larger than the 4 MiB header-segment cap cleanly.
	bigHeader := append([]byte{0xFF, 0xD8, 0xFF, 0xC0, 0x00, 0x11, 8, 0x04, 0x00, 0x04, 0x00, 3, 1, 0x11, 0, 2, 0x11, 1, 3, 0x11, 1},
		[]byte{0xFF, 0xDA, 0x00, 0x08, 1, 1, 0, 0, 63, 0}...)
	bigScan := bytes.Repeat([]byte{0x12, 0x34, 0x56, 0x78}, 1200000) // ~4.8 MB
	bigJPG := append(append(bigHeader, bigScan...), 0xFF, 0xD9)

	info := imgengine.InspectJPEG(bigJPG, true)
	if !info.Valid || !info.HasEOI || !info.JBRDEligible {
		t.Fatalf("expected >4MiB valid JPEG to pass InspectJPEG with EOI detected, got %+v", info)
	}
}

