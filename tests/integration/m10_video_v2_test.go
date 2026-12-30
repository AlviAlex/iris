package integration_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/storage"
	"path/filepath"
	"testing"
)

func buildSyntheticY4M(width, height, frames int) []byte {
	var b bytes.Buffer
	b.WriteString("YUV4MPEG2 W16 H16 F30:1 Ip A1:1 C420\n")
	frameBytes := width*height + (width/2)*(height/2)*2
	for f := 0; f < frames; f++ {
		b.WriteString("FRAME\n")
		// Smooth gradient pattern typical of uncompressed clean capture frames
		b.Write(bytes.Repeat([]byte{byte(0x20 + f), 0x22, 0x24, 0x26}, frameBytes/4))
	}
	b.WriteString("TRAILING-Y4M-META")
	return b.Bytes()
}

func TestM10VideoV2Y4MAndUntrustedYUVRejection(t *testing.T) {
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
	gw.SetManifestHMACKey([]byte("m10-video-v2-hmac-key"))

	// 1. Self-describing YUV4MPEG2 raw video -> compresses via Video Engine V2 (v2-raw-zstd)
	y4mOrig := buildSyntheticY4M(16, 16, 40)
	y4mSum := sha256.Sum256(y4mOrig)
	wantSHA := hex.EncodeToString(y4mSum[:])

	uploaded, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "capture.y4m",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(y4mOrig),
	})
	if err != nil {
		t.Fatalf("Upload Y4M: %v", err)
	}
	rep := uploaded.ActiveRepresentation
	if rep.Engine != "video" || rep.Codec != "v2-raw-zstd" {
		t.Fatalf("expected active video/v2-raw-zstd representation, got %s/%s", rep.Engine, rep.Codec)
	}
	if rep.StoredSize >= rep.OriginalSize {
		t.Fatalf("expected V2 compressed size (%d) < original (%d)", rep.StoredSize, rep.OriginalSize)
	}
	if rep.ReconstructedSHA256 != wantSHA {
		t.Fatalf("reconstructed SHA mismatch")
	}

	var restored bytes.Buffer
	if _, err := gw.Download(ctx, uploaded.LogicalObject.ID, &restored); err != nil {
		t.Fatalf("Download Y4M: %v", err)
	}
	if !bytes.Equal(restored.Bytes(), y4mOrig) {
		t.Fatal("downloaded V2 raw Y4M bytes mismatch")
	}

	// 2. Headerless raw .yuv WITHOUT trusted layout -> MUST NOT guess dimensions; retains identity safely!
	rawHeaderless := bytes.Repeat([]byte{0x10, 0x80, 0x80, 0x11}, 2048)
	rawRes, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "headerless.yuv",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(rawHeaderless),
	})
	if err != nil {
		t.Fatalf("Upload headerless .yuv: %v", err)
	}
	if rawRes.ActiveRepresentation.Engine != "identity" {
		t.Fatalf("expected ambiguous headerless .yuv to retain identity (never guess layout), got %s", rawRes.ActiveRepresentation.Engine)
	}
}

