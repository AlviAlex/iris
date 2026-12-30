package benchmarks_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	gzipcodec "iris/internal/compression/gzip"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"strings"
	"testing"
	"time"
)

// TestM7MeasuredTextCorpus runs deterministic real encode/decode comparisons across Zstd levels,
// Zstd + Dictionary, and Gzip baseline on a local structured text corpus and logs genuine MR numbers.
func TestM7MeasuredTextCorpus(t *testing.T) {
	ctx := context.Background()
	zstdImpl := zstdcodec.New()
	gzipImpl := gzipcodec.New()

	// Build a repetitive JSON training sample + small JSON payload for dictionary comparison
	var dictSamples [][]byte
	for i := 0; i < 64; i++ {
		dictSamples = append(dictSamples, []byte(fmt.Sprintf(
			`{"ts":"2026-12-15T10:00:%02dZ","svc":"iris-gateway","op":"PUT","tenant":"acme-storage","region":"ap-south-1","status":201}`, i%60)))
	}
	dictBytes, err := zstdcodec.BuildDictionary(7001, dictSamples, "default")
	if err != nil {
		t.Fatalf("BuildDictionary: %v", err)
	}

	corpus := map[string][]byte{
		"small_json_1k": []byte(strings.Repeat(`{"ts":"2026-12-15T10:05:11Z","svc":"iris-gateway","op":"PUT","tenant":"acme-storage","region":"ap-south-1","status":201}`+"\n", 10)),
		"log_100k":      []byte(strings.Repeat("2026-12-15T12:00:00Z INFO [iris-scheduler] job completed sha256=e3b0c44298fc1c14 savings=78.4%\r\n", 1000)),
		"csv_64k":       []byte("id,timestamp,service,bytes_in,bytes_out,status\r\n" + strings.Repeat("1042,2026-12-15T12:00:00Z,gateway,65536,4096,active\r\n", 1200)),
		"xml_48k":       []byte("<?xml version=\"1.0\"?>\n<batch>\n" + strings.Repeat("  <record id=\"99\" engine=\"text\" codec=\"zstd\" verified=\"true\"/>\n", 750) + "</batch>\n"),
	}

	type variant struct {
		label string
		codec registry.Codec
		opts  registry.CompressOptions
		lim   registry.Limits
	}
	variants := []variant{
		{label: "zstd-fast", codec: zstdImpl, opts: registry.CompressOptions{Level: "fast"}},
		{label: "zstd-default", codec: zstdImpl, opts: registry.CompressOptions{Level: "default"}},
		{label: "zstd-best", codec: zstdImpl, opts: registry.CompressOptions{Level: "best"}},
		{label: "zstd-dict", codec: zstdImpl, opts: registry.CompressOptions{Level: "default", Dictionary: dictBytes}, lim: registry.Limits{Dictionary: dictBytes}},
		{label: "gzip-default", codec: gzipImpl, opts: registry.CompressOptions{Level: "default"}},
	}

	for name, raw := range corpus {
		origSHA := sha256.Sum256(raw)
		for _, v := range variants {
			var comp bytes.Buffer
			t0 := time.Now()
			if _, err := v.codec.Compress(ctx, bytes.NewReader(raw), &comp, v.opts); err != nil {
				t.Fatalf("%s/%s compress: %v", name, v.label, err)
			}
			encDur := time.Since(t0)

			var dec bytes.Buffer
			t1 := time.Now()
			lim := v.lim
			lim.MaxDecompressedBytes = int64(len(raw))
			if err := v.codec.Decompress(ctx, bytes.NewReader(comp.Bytes()), &dec, lim); err != nil {
				t.Fatalf("%s/%s decompress: %v", name, v.label, err)
			}
			decDur := time.Since(t1)

			if sha256.Sum256(dec.Bytes()) != origSHA || !bytes.Equal(dec.Bytes(), raw) {
				t.Fatalf("%s/%s exact-byte SHA-256 verification FAILED", name, v.label)
			}
			ratio := float64(comp.Len()) / float64(len(raw))
			t.Logf("MR | fixture=%s | variant=%s | orig=%d | stored=%d | ratio=%.4f | enc=%s | dec=%s | sha256=EXACT",
				name, v.label, len(raw), comp.Len(), ratio, encDur.Round(time.Microsecond), decDur.Round(time.Microsecond))
		}
	}
}

