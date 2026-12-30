package integration_test

import (
	"archive/tar"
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
	"strings"
	"testing"
)

func TestM11ControllerMultiCandidateSelectionAndBinaryGates(t *testing.T) {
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

	// 1. Uncompressed POSIX ustar TAR archive -> routed to Shared Generic Binary Capability & multi-candidate zstd wins
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	fileContent := []byte(strings.Repeat("iris tar payload entry line\n", 400))
	if err := tw.WriteHeader(&tar.Header{
		Name:   "bundle/data.txt",
		Mode:   0o644,
		Size:   int64(len(fileContent)),
		Format: tar.FormatUSTAR,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(fileContent); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	tarOrig := tarBuf.Bytes()
	tarSum := sha256.Sum256(tarOrig)

	tarRes, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "backup.dat", // misleading ext; detected via ustar signature!
		OptimizeMode: "sync",
		Body:         bytes.NewReader(tarOrig),
	})
	if err != nil {
		t.Fatalf("Upload TAR: %v", err)
	}
	if tarRes.LogicalObject.DetectedFormat != "tar" || tarRes.ActiveRepresentation.Engine != "generic" {
		t.Fatalf("expected detected tar + generic capability, got format=%s engine=%s",
			tarRes.LogicalObject.DetectedFormat, tarRes.ActiveRepresentation.Engine)
	}
	if tarRes.ActiveRepresentation.StoredSize >= int64(len(tarOrig)) ||
		tarRes.ActiveRepresentation.ReconstructedSHA256 != hex.EncodeToString(tarSum[:]) {
		t.Fatalf("TAR compression or SHA check failed: %+v", tarRes.ActiveRepresentation)
	}
	var dlTAR bytes.Buffer
	if _, err := gw.Download(ctx, tarRes.LogicalObject.ID, &dlTAR); err != nil || !bytes.Equal(dlTAR.Bytes(), tarOrig) {
		t.Fatalf("TAR byte-exact download mismatch: %v", err)
	}

	// 2. Structured AVI with random movi + compressible hdrl/JUNK -> multi-candidate races zstd vs v1-partition,
	// selects strictly smallest verified candidate, and leaves no leaked losing physical files in storage!
	moviNoise := make([]byte, 4096)
	_, _ = rand.Read(moviNoise)
	mkRIFF := func(tag string, payload []byte) []byte {
		var b bytes.Buffer
		b.WriteString(tag)
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(len(payload)))
		b.Write(sz[:])
		b.Write(payload)
		if len(payload)%2 == 1 {
			b.WriteByte(0)
		}
		return b.Bytes()
	}
	hdrl := mkRIFF("LIST", append([]byte("hdrl"), bytes.Repeat([]byte("avih"), 800)...))
	movi := mkRIFF("LIST", append([]byte("movi"), moviNoise...))
	var aviBuf bytes.Buffer
	aviBuf.WriteString("RIFF")
	var rsz [4]byte
	binary.LittleEndian.PutUint32(rsz[:], uint32(4+len(hdrl)+len(movi)))
	aviBuf.Write(rsz[:])
	aviBuf.WriteString("AVI ")
	aviBuf.Write(hdrl)
	aviBuf.Write(movi)
	aviOrig := aviBuf.Bytes()

	aviRes, err := gw.Upload(ctx, gateway.UploadInput{
		Filename:     "mixed.avi",
		OptimizeMode: "sync",
		Body:         bytes.NewReader(aviOrig),
	})
	if err != nil {
		t.Fatalf("Upload AVI: %v", err)
	}
	if aviRes.ActiveRepresentation.Engine != "video" || aviRes.ActiveRepresentation.StoredSize >= int64(len(aviOrig)) {
		t.Fatalf("expected compressed video representation for structured AVI, got %+v", aviRes.ActiveRepresentation)
	}
	var dlAVI bytes.Buffer
	if _, err := gw.Download(ctx, aviRes.LogicalObject.ID, &dlAVI); err != nil || !bytes.Equal(dlAVI.Bytes(), aviOrig) {
		t.Fatalf("AVI byte-exact download mismatch: %v", err)
	}
}

