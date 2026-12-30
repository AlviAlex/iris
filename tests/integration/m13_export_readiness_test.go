package integration_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"iris/internal/catalog"
	"iris/internal/gateway"
	"iris/internal/recovery"
	"iris/internal/storage"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestM13LosslessExportMigrationAndBackupRestore(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "iris.db")
	store, err := storage.NewLocalStore(filepath.Join(tmp, "objects"))
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()

	gw := gateway.New(store, cat)
	gw.SetManifestHMACKey([]byte("m13-release-acceptance-hmac-key"))

	// Build objects across EVERY IRIS engine + generic binary + malformed fallback:
	jsonPayload := []byte(strings.Repeat(`{"release":"M13","verified":true}`+"\n", 300))
	tiffPayload := append([]byte{'I', 'I', '*', 0x00, 0x08, 0x00, 0x00, 0x00}, bytes.Repeat([]byte{0x10, 0x20, 0x30, 0x40}, 3000)...)

	mdat := make([]byte, 4096)
	_, _ = rand.Read(mdat)
	mkBox := func(tag string, p []byte) []byte {
		var b bytes.Buffer
		var sz [4]byte
		binary.BigEndian.PutUint32(sz[:], uint32(8+len(p)))
		b.Write(sz[:])
		b.WriteString(tag)
		b.Write(p)
		return b.Bytes()
	}
	mp4Payload := bytes.Join([][]byte{
		mkBox("ftyp", []byte("isom\x00\x00\x02\x00isommp41")),
		mkBox("moov", bytes.Repeat([]byte("mvhd-trak-metadata-"), 250)),
		mkBox("mdat", mdat),
		mkBox("free", bytes.Repeat([]byte{0}, 4096)),
	}, nil)

	y4mPayload := func() []byte {
		var b bytes.Buffer
		b.WriteString("YUV4MPEG2 W16 H16 F30:1 Ip A1:1 C420\n")
		fb := 16*16 + 8*8*2
		for f := 0; f < 30; f++ {
			b.WriteString("FRAME\n")
			b.Write(bytes.Repeat([]byte{byte(0x10 + f), 0x11}, fb/2))
		}
		return b.Bytes()
	}()

	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	tb := bytes.Repeat([]byte("tar-archive-entry\n"), 200)
	_ = tw.WriteHeader(&tar.Header{Name: "doc.txt", Mode: 0o644, Size: int64(len(tb)), Format: tar.FormatUSTAR})
	_, _ = tw.Write(tb)
	_ = tw.Close()
	tarPayload := tarBuf.Bytes()

	malformedPNG := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 1, 'B', 'A', 'D', '!'}

	inputs := []struct {
		filename   string
		logicalKey string
		payload    []byte
		wantEngine string
	}{
		// Traversal-attempt logicalKey must safely contain inside exportDir!
		{filename: "app.json", logicalKey: "../../etc/escape/app.json", payload: jsonPayload, wantEngine: "text"},
		{filename: "scan.tiff", logicalKey: "images/scan.tiff", payload: tiffPayload, wantEngine: "image"},
		{filename: "clip.mp4", logicalKey: "video/clip.mp4", payload: mp4Payload, wantEngine: "video"},
		{filename: "raw.y4m", logicalKey: "video/raw.y4m", payload: y4mPayload, wantEngine: "video"},
		{filename: "bundle.tar", logicalKey: "archives/bundle.tar", payload: tarPayload, wantEngine: "generic"},
		{filename: "broken.png", logicalKey: "malformed/broken.png", payload: malformedPNG, wantEngine: "identity"},
	}

	wantSums := make(map[string][32]byte)
	for _, tc := range inputs {
		sum := sha256.Sum256(tc.payload)
		wantSums[tc.logicalKey] = sum
		res, err := gw.Upload(ctx, gateway.UploadInput{
			Filename:     tc.filename,
			LogicalKey:   tc.logicalKey,
			OptimizeMode: "sync",
			Body:         bytes.NewReader(tc.payload),
		})
		if err != nil {
			t.Fatalf("Upload(%s): %v", tc.filename, err)
		}
		if res.ActiveRepresentation.Engine != tc.wantEngine {
			t.Fatalf("%s engine got %q, want %q", tc.filename, res.ActiveRepresentation.Engine, tc.wantEngine)
		}
	}

	// 1. Export full zero-lock-in original bundle
	exportDir := filepath.Join(tmp, "export-bundle")
	rep, err := gw.ExportOriginalBundle(ctx, exportDir)
	if err != nil {
		t.Fatalf("ExportOriginalBundle: %v", err)
	}
	if rep.ExportedObjects != len(inputs) {
		t.Fatalf("expected %d exported objects, got %d", len(inputs), rep.ExportedObjects)
	}

	// 2. Verify every exported raw file independently via SHA-256 + byte length
	man, err := recovery.VerifyExportBundle(exportDir)
	if err != nil {
		t.Fatalf("VerifyExportBundle: %v", err)
	}
	for _, entry := range man.Entries {
		absFile, err := recovery.ResolveContainedExportPath(exportDir, entry.RelativePath)
		if err != nil {
			t.Fatalf("ResolveContainedExportPath(%s): %v", entry.RelativePath, err)
		}
		diskBytes, err := os.ReadFile(absFile)
		if err != nil {
			t.Fatalf("ReadFile exported %s: %v", absFile, err)
		}
		if sha256.Sum256(diskBytes) != wantSums[entry.LogicalKey] {
			t.Fatalf("exported original bytes mismatch for %s", entry.LogicalKey)
		}
	}

	// 3. Tamper with an exported file -> VerifyExportBundle must reject loudly
	firstTarget, _ := recovery.ResolveContainedExportPath(exportDir, man.Entries[0].RelativePath)
	rawFirst, _ := os.ReadFile(firstTarget)
	rawFirst[0] ^= 0xFF
	_ = os.WriteFile(firstTarget, rawFirst, 0o644)
	if _, err := recovery.VerifyExportBundle(exportDir); err == nil {
		t.Fatal("expected VerifyExportBundle to reject tampered exported file")
	}

	// 4. Backup & restore SQLite catalog cleanly
	backupPath := filepath.Join(tmp, "iris-backup.db")
	restoredPath := filepath.Join(tmp, "iris-restored.db")
	if err := gw.BackupCatalog(ctx, backupPath); err != nil {
		t.Fatalf("BackupCatalog: %v", err)
	}
	if err := catalog.RestoreFromBackup(ctx, backupPath, restoredPath); err != nil {
		t.Fatalf("RestoreFromBackup: %v", err)
	}
	restoredCat, err := catalog.Open(restoredPath)
	if err != nil {
		t.Fatalf("Open restored catalog: %v", err)
	}
	defer restoredCat.Close()
	objs, err := restoredCat.ListObjects(ctx)
	if err != nil || len(objs) != len(inputs) {
		t.Fatalf("restored catalog objects=%d want=%d err=%v", len(objs), len(inputs), err)
	}
}

