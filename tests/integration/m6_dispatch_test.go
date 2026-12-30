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

func TestM6EndToEndEngineDispatchAndInversePipeline(t *testing.T) {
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

	tiffPayload := append([]byte{'I', 'I', '*', 0x00, 0x08, 0x00, 0x00, 0x00}, bytes.Repeat([]byte{0xAB, 0xCD, 0xEF, 0x00}, 4000)...)
	aviPayload := append([]byte{'R', 'I', 'F', 'F', 0x00, 0x40, 0x00, 0x00, 'A', 'V', 'I', ' '}, bytes.Repeat([]byte("00dc\x00\x10\x00\x00FRAME"), 2000)...)
	jsonPayload := []byte(bytes.Repeat([]byte(`{"engine":"text","exact":true}`+"\n"), 500))
	sqlitePayload := bytes.Repeat([]byte("SQLite format 3\x00PAGE"), 1000)
	malformedPNG := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0, 0, 0, 13, 'X', 'X', 'X', 'X'}
	ambiguousText := []byte("ordinary ascii masquerading as a png\n")

	cases := []struct {
		name       string
		filename   string
		payload    []byte
		wantEngine string
	}{
		{name: "Text Engine route", filename: "events.json", payload: jsonPayload, wantEngine: "text"},
		{name: "Image Engine route", filename: "raw.tiff", payload: tiffPayload, wantEngine: "image"},
		{name: "Video Engine route", filename: "clip.avi", payload: aviPayload, wantEngine: "video"},
		{name: "Generic Binary route", filename: "data.db", payload: sqlitePayload, wantEngine: "generic"},
		{name: "Malformed PNG identity route", filename: "broken.png", payload: malformedPNG, wantEngine: "identity"},
		{name: "Ambiguous plain text with png ext", filename: "fake.png", payload: ambiguousText, wantEngine: "identity"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sum := sha256.Sum256(tc.payload)
			wantSHA := hex.EncodeToString(sum[:])

			uploaded, err := gw.Upload(ctx, gateway.UploadInput{
				Filename:     tc.filename,
				OptimizeMode: "sync",
				Body:         bytes.NewReader(tc.payload),
			})
			if err != nil {
				t.Fatalf("Upload(%s): %v", tc.filename, err)
			}
			if uploaded.ActiveRepresentation.Engine != tc.wantEngine {
				t.Fatalf("engine got %q, want %q", uploaded.ActiveRepresentation.Engine, tc.wantEngine)
			}
			if uploaded.ActiveRepresentation.ReconstructedSHA256 != wantSHA {
				t.Fatalf("reconstructed SHA mismatch: got %s, want %s", uploaded.ActiveRepresentation.ReconstructedSHA256, wantSHA)
			}

			var downloaded bytes.Buffer
			if _, err := gw.Download(ctx, uploaded.LogicalObject.ID, &downloaded); err != nil {
				t.Fatalf("Download(%s): %v", tc.filename, err)
			}
			if !bytes.Equal(downloaded.Bytes(), tc.payload) {
				t.Fatalf("downloaded bytes do not match original for %s", tc.filename)
			}
		})
	}
}

