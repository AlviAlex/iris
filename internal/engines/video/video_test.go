package video_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/detector"
	"iris/internal/engines/contract"
	videngine "iris/internal/engines/video"
	"testing"
)

func makeISOBMFFBox(boxType string, payload []byte) []byte {
	var b bytes.Buffer
	var sz [4]byte
	binary.BigEndian.PutUint32(sz[:], uint32(8+len(payload)))
	b.Write(sz[:])
	b.WriteString(boxType)
	b.Write(payload)
	return b.Bytes()
}

func makeRIFFChunk(tag string, payload []byte) []byte {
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

func TestVideoEngineRoundTripAndSafety(t *testing.T) {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	eng := videngine.New(codecs)

	if eng.Name() != "video" {
		t.Fatalf("expected name video, got %s", eng.Name())
	}

	aviPrefix := []byte{'R', 'I', 'F', 'F', 0x00, 0x40, 0x00, 0x00, 'A', 'V', 'I', ' '}
	orig := append(aviPrefix, bytes.Repeat([]byte("LIST\x10\x00\x00\x00movi00db\x00\x00\x00\x00"), 1000)...)
	origSHA := sha256.Sum256(orig)

	det := detector.DetectionResult{
		Outcome:  detector.OutcomeSupportedCandidate,
		Format:   "avi",
		Category: detector.CategoryVideo,
	}
	if !eng.Supports(det) {
		t.Fatal("expected video engine to support AVI")
	}

	ctx := context.Background()
	cands, err := eng.Candidates(ctx, det, int64(len(orig)), "")
	if err != nil || len(cands) == 0 {
		t.Fatalf("expected non-empty AVI candidates, err=%v len=%d", err, len(cands))
	}

	var compressed bytes.Buffer
	stageOut, err := eng.Compress(ctx, cands[0], bytes.NewReader(orig), &compressed, contract.ResourceBudget{})
	if err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if stageOut.Engine != "video" || stageOut.Codec != "zstd" {
		t.Fatalf("unexpected StageOutput: %+v", stageOut)
	}
	if compressed.Len() >= len(orig) {
		t.Fatalf("expected AVI compression reduction: orig=%d comp=%d", len(orig), compressed.Len())
	}

	var restored bytes.Buffer
	err = eng.Decompress(ctx, stageOut.Codec, bytes.NewReader(compressed.Bytes()), &restored, contract.DecodeLimits{
		MaxDecompressedBytes: int64(len(orig)),
	})
	if err != nil {
		t.Fatalf("Decompress: %v", err)
	}
	if sha256.Sum256(restored.Bytes()) != origSHA || !bytes.Equal(restored.Bytes(), orig) {
		t.Fatal("exact-byte SHA-256 mismatch on restored AVI")
	}

	var bad bytes.Buffer
	if _, err := eng.Compress(ctx, cands[0], bytes.NewReader([]byte("FAKE_VIDEO")), &bad, contract.ResourceBudget{}); err == nil {
		t.Fatal("expected video engine to reject invalid container bytes")
	}
}

func TestVideoV1PartitionMP4AVIAndInvariants(t *testing.T) {
	codecs := registry.New()
	_ = codecs.Register(zstdcodec.New())
	eng := videngine.New(codecs)
	ctx := context.Background()

	// 1. MP4 fixture: ftyp + compressible moov + random incompressible mdat + compressible free + opaque uuid
	mdatNoise := make([]byte, 8192)
	_, _ = rand.Read(mdatNoise)
	mp4Orig := bytes.Join([][]byte{
		makeISOBMFFBox("ftyp", []byte("isom\x00\x00\x02\x00isommp41")),
		makeISOBMFFBox("moov", bytes.Repeat([]byte("mvhd-trak-mdia-sample-table-"), 150)),
		makeISOBMFFBox("mdat", mdatNoise),
		makeISOBMFFBox("free", bytes.Repeat([]byte{0x00}, 4096)),
		makeISOBMFFBox("uuid", []byte("CUSTOM-OPAQUE-USER-BOX-123456789")),
	}, nil)
	mp4SHA := sha256.Sum256(mp4Orig)

	spans, err := videngine.ParseISOBMFFTopLevel(mp4Orig)
	if err != nil {
		t.Fatalf("ParseISOBMFFTopLevel: %v", err)
	}
	framed, smap, err := videngine.CompressV1Partition(ctx, codecs, mp4Orig, "mp4", spans, "default")
	if err != nil {
		t.Fatalf("CompressV1Partition MP4: %v", err)
	}
	if len(smap.Regions) != 5 {
		t.Fatalf("expected 5 non-overlapping MP4 regions, got %d", len(smap.Regions))
	}
	// mdat and uuid must remain strictly opaque ("none"); moov & free compressed ("zstd")
	if smap.Regions[1].CodecID != "zstd" || smap.Regions[2].CodecID != "none" || smap.Regions[3].CodecID != "zstd" || smap.Regions[4].CodecID != "none" {
		t.Fatalf("unexpected V1 region codec assignment: %+v", smap.Regions)
	}
	// Verify splice envelope + payload is smaller than original MP4
	if framed.Len() >= len(mp4Orig) {
		t.Fatalf("expected V1 partitioned MP4 size reduction: orig=%d stored=%d", len(mp4Orig), framed.Len())
	}

	var restoredMP4 bytes.Buffer
	if err := eng.Decompress(ctx, videngine.CodecV1Partition, bytes.NewReader(framed.Bytes()), &restoredMP4, contract.DecodeLimits{
		MaxDecompressedBytes: int64(len(mp4Orig)),
	}); err != nil {
		t.Fatalf("Decompress V1 MP4: %v", err)
	}
	if sha256.Sum256(restoredMP4.Bytes()) != mp4SHA || !bytes.Equal(restoredMP4.Bytes(), mp4Orig) {
		t.Fatal("V1 MP4 exact-byte SHA-256 mismatch")
	}

	// Corrupt a trailing stored byte -> V1 reconstructer must reject region SHA mismatch
	corruptV1 := append([]byte(nil), framed.Bytes()...)
	corruptV1[len(corruptV1)-5] ^= 0xFF
	var badMP4 bytes.Buffer
	if err := eng.Decompress(ctx, videngine.CodecV1Partition, bytes.NewReader(corruptV1), &badMP4, contract.DecodeLimits{
		MaxDecompressedBytes: int64(len(mp4Orig)),
	}); err == nil {
		t.Fatal("expected corrupt V1 payload to fail region/file SHA verification")
	}

	// 2. Structured AVI fixture: RIFF header + LIST:hdrl + JUNK + LIST:movi (random) + idx1
	moviNoise := make([]byte, 4096)
	_, _ = rand.Read(moviNoise)
	hdrlChunk := makeRIFFChunk("LIST", append([]byte("hdrl"), bytes.Repeat([]byte("avihstrhstrf"), 200)...))
	junkChunk := makeRIFFChunk("JUNK", bytes.Repeat([]byte{0}, 2048))
	moviChunk := makeRIFFChunk("LIST", append([]byte("movi"), moviNoise...))
	idx1Chunk := makeRIFFChunk("idx1", bytes.Repeat([]byte("00dc\x10\x00\x00\x00"), 300))
	bodySize := 4 + len(hdrlChunk) + len(junkChunk) + len(moviChunk) + len(idx1Chunk)
	var aviBuf bytes.Buffer
	aviBuf.WriteString("RIFF")
	var rsz [4]byte
	binary.LittleEndian.PutUint32(rsz[:], uint32(bodySize))
	aviBuf.Write(rsz[:])
	aviBuf.WriteString("AVI ")
	aviBuf.Write(hdrlChunk)
	aviBuf.Write(junkChunk)
	aviBuf.Write(moviChunk)
	aviBuf.Write(idx1Chunk)
	aviOrig := aviBuf.Bytes()

	aviSpans, err := videngine.ParseAVITopLevel(aviOrig)
	if err != nil {
		t.Fatalf("ParseAVITopLevel: %v", err)
	}
	aviFramed, aviMap, err := videngine.CompressV1Partition(ctx, codecs, aviOrig, "avi", aviSpans, "default")
	if err != nil {
		t.Fatalf("CompressV1Partition AVI: %v", err)
	}
	if aviMap.Regions[3].RegionClass != videngine.RegionMedia || aviMap.Regions[3].CodecID != "none" {
		t.Fatalf("expected AVI LIST:movi to remain opaque media_payload, got %+v", aviMap.Regions[3])
	}
	var restoredAVI bytes.Buffer
	if err := eng.Decompress(ctx, videngine.CodecV1Partition, bytes.NewReader(aviFramed.Bytes()), &restoredAVI, contract.DecodeLimits{
		MaxDecompressedBytes: int64(len(aviOrig)),
	}); err != nil {
		t.Fatalf("Decompress V1 AVI: %v", err)
	}
	if !bytes.Equal(restoredAVI.Bytes(), aviOrig) {
		t.Fatal("V1 AVI exact-byte mismatch")
	}

	// 3. ValidatePartition invariant rejection checks (gap, overlap, parent/child duplicate)
	if err := videngine.ValidatePartition(20, []videngine.PartitionRegion{
		{RegionOrder: 0, OriginalOffset: 0, OriginalLength: 10, StoredOffset: 0, StoredLength: 5, CodecID: "zstd"},
		{RegionOrder: 1, OriginalOffset: 12, OriginalLength: 8, StoredOffset: 5, StoredLength: 8, CodecID: "none"}, // gap [10..12)
	}); err == nil {
		t.Fatal("expected ValidatePartition to reject byte gap")
	}
	if err := videngine.ValidatePartition(20, []videngine.PartitionRegion{
		{RegionOrder: 0, OriginalOffset: 0, OriginalLength: 12, StoredOffset: 0, StoredLength: 12, CodecID: "none"},
		{RegionOrder: 1, OriginalOffset: 10, OriginalLength: 10, StoredOffset: 12, StoredLength: 10, CodecID: "none"}, // overlap / parent-child duplicate
	}); err == nil {
		t.Fatal("expected ValidatePartition to reject overlapping ranges")
	}

	// 4. Malformed overflow ISO-BMFF box rejected cleanly
	badMP4Box := []byte{0x00, 0x00, 0x00, 0x04, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'} // size 4 < 8
	if _, err := videngine.ParseISOBMFFTopLevel(badMP4Box); err == nil {
		t.Fatal("expected ParseISOBMFFTopLevel to reject invalid box size < 8")
	}
}
