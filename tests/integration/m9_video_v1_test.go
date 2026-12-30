package integration_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/storage"
	"path/filepath"
	"testing"
)

func buildMP4Box(boxType string, payload []byte) []byte {
	var b bytes.Buffer
	var sz [4]byte
	binary.BigEndian.PutUint32(sz[:], uint32(8+len(payload)))
	b.Write(sz[:])
	b.WriteString(boxType)
	b.Write(payload)
	return b.Bytes()
}

func TestM9VideoV1MP4PartitionEndToEnd(t *testing.T) {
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
	gw.SetManifestHMACKey([]byte("m9-video-v1-hmac-key"))

	// Build metadata-heavy MP4: small ftyp + large compressible moov + random H.264 mdat + zero free padding
	mdat := make([]byte, 8192)
	_, _ = rand.Read(mdat)
	mp4Payload := bytes.Join([][]byte{
		buildMP4Box("ftyp", []byte("isom\x00\x00\x02\x00isommp41")),
		buildMP4Box("moov", bytes.Repeat([]byte("mvhd-trak-stbl-sample-index-metadata-"), 300)),
		buildMP4Box("mdat", mdat),
		buildMP4Box("free", bytes.Repeat([]byte{0x00}, 6144)),
	}, nil)
	mp4Sum := sha256.Sum256(mp4Payload)
	wantSHA := hex.EncodeToString(mp4Sum[:])

	uploaded, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "clip.mp4",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(mp4Payload),
	})
	if err != nil {
		t.Fatalf("Upload MP4: %v", err)
	}
	rep := uploaded.ActiveRepresentation
	if rep.Engine != "video" || rep.Codec != "v1-partition" {
		t.Fatalf("expected active video/v1-partition representation, got %s/%s", rep.Engine, rep.Codec)
	}
	if rep.StoredSize >= rep.OriginalSize {
		t.Fatalf("expected stored size %d < original size %d", rep.StoredSize, rep.OriginalSize)
	}
	if rep.ReconstructedSHA256 != wantSHA {
		t.Fatalf("reconstructed SHA mismatch")
	}

	if _, err := gw.VerifyStoredManifest(ctx, rep.ManifestKey); err != nil {
		t.Fatalf("VerifyStoredManifest: %v", err)
	}

	var restored bytes.Buffer
	if _, err := gw.Download(ctx, uploaded.LogicalObject.ID, &restored); err != nil {
		t.Fatalf("Download MP4: %v", err)
	}
	if !bytes.Equal(restored.Bytes(), mp4Payload) {
		t.Fatal("downloaded V1 partitioned MP4 does not match exact original bytes")
	}
}

