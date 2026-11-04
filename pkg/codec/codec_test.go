package codec

import (
	"bytes"
	"context"
	"crypto/rand"
	"iris/pkg/router"
	"testing"
)

func TestCodecsRoundtrip(t *testing.T) {
	ctx := context.Background()

	// 1. OpenZL Test
	t.Run("OpenZL Roundtrip", func(t *testing.T) {
		ozl := NewOpenZLCodec()
		original := []byte("field1,field2,field3\nalpha,beta,gamma\n100,200,300\nrepeating text repeating text repeating text\n")
		// Duplicate to test block compression
		for i := 0; i < 50; i++ {
			original = append(original, []byte("more repeated lines with high redundancy in tabular schema\n")...)
		}

		var encoded bytes.Buffer
		err := ozl.Encode(ctx, bytes.NewReader(original), &encoded, router.CodecOptions{Level: 6})
		if err != nil {
			t.Fatalf("OpenZL Encode failed: %v", err)
		}

		if encoded.Len() >= len(original) {
			t.Logf("Notice: small input payload size %d vs compressed %d", len(original), encoded.Len())
		}

		var decoded bytes.Buffer
		err = ozl.Decode(ctx, bytes.NewReader(encoded.Bytes()), &decoded)
		if err != nil {
			t.Fatalf("OpenZL Decode failed: %v", err)
		}

		if !bytes.Equal(original, decoded.Bytes()) {
			t.Fatalf("OpenZL decoded content does not match original")
		}
	})

	// 2. AVIF Test
	t.Run("AVIF Roundtrip", func(t *testing.T) {
		avif := NewAVIFCodec()
		original := make([]byte, 4096)
		_, _ = rand.Read(original) // simulate image raster bytes

		var encoded bytes.Buffer
		err := avif.Encode(ctx, bytes.NewReader(original), &encoded, router.CodecOptions{Quality: 85})
		if err != nil {
			t.Fatalf("AVIF Encode failed: %v", err)
		}

		var decoded bytes.Buffer
		err = avif.Decode(ctx, bytes.NewReader(encoded.Bytes()), &decoded)
		if err != nil {
			t.Fatalf("AVIF Decode failed: %v", err)
		}

		if !bytes.Equal(original, decoded.Bytes()) {
			t.Fatalf("AVIF decoded content does not match original")
		}
	})

	// 3. AV1 Test
	t.Run("AV1 Video Roundtrip", func(t *testing.T) {
		av1 := NewAV1Codec()
		original := make([]byte, 64*1024)
		for i := range original {
			original[i] = byte(i % 256)
		}

		var encoded bytes.Buffer
		err := av1.Encode(ctx, bytes.NewReader(original), &encoded, router.CodecOptions{GOPSize: 2})
		if err != nil {
			t.Fatalf("AV1 Encode failed: %v", err)
		}

		var decoded bytes.Buffer
		err = av1.Decode(ctx, bytes.NewReader(encoded.Bytes()), &decoded)
		if err != nil {
			t.Fatalf("AV1 Decode failed: %v", err)
		}

		if !bytes.Equal(original, decoded.Bytes()) {
			t.Fatalf("AV1 decoded content does not match original")
		}
	})
}
