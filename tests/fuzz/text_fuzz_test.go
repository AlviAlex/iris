package fuzz_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/detector"
	"iris/internal/engines/contract"
	"iris/internal/engines/text"
	"testing"
	"unicode/utf8"
)

func FuzzTextEngineExactByteRoundTrip(f *testing.F) {
	f.Add([]byte("hello iris\r\nline 2\n"))
	f.Add([]byte("\xEF\xBB\xBF{\"z\":1,\"a\":[1,2,3]}\n"))
	f.Add([]byte("a,b,c\n1,2,3\n"))

	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	eng := text.New(codecs)
	reg := detector.NewRegistry()

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 || len(data) > 1<<20 || !utf8.Valid(data) {
			return
		}
		det := reg.DetectBytes(data, "fuzz.txt", "text/plain")
		if !eng.Supports(det) {
			return
		}
		ctx := context.Background()
		var comp bytes.Buffer
		stage, err := eng.Compress(ctx, contract.CandidateSpec{Engine: text.EngineName, Codec: "zstd", Level: "fast"}, bytes.NewReader(data), &comp, contract.ResourceBudget{})
		if err != nil {
			// Invalid control chars (e.g. NUL) legitimately rejected by TextEngine
			return
		}
		var out bytes.Buffer
		if err := eng.Decompress(ctx, stage.Codec, bytes.NewReader(comp.Bytes()), &out, contract.DecodeLimits{MaxDecompressedBytes: int64(len(data))}); err != nil {
			t.Fatalf("Decompress failed on valid compressed output: %v", err)
		}
		if sha256.Sum256(out.Bytes()) != sha256.Sum256(data) || !bytes.Equal(out.Bytes(), data) {
			t.Fatalf("byte-exact mismatch on fuzz input of len %d", len(data))
		}
	})
}

