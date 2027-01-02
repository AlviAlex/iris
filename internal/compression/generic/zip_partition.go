package generic

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"iris/internal/engines/contract"
	"sort"
	"strconv"
)

const (
	// CodecZIPPartition safely compresses uncompressed zip.Store (method=0) entries inside ZIP archives
	// while keeping local headers, compressed Deflate entries, central directory, and EOCD verbatim.
	CodecZIPPartition = "zip-partition"

	zipPartitionMagic   = "IRISZIP1"
	maxZIPPartitionSize = 128 << 20
	maxZIPRegionCount   = 65536
)

const (
	zipRegionRaw  uint8 = 0
	zipRegionZstd uint8 = 1
)

type zipSpan struct {
	start  int
	end    int
	kind   uint8
	stored []byte
}

// CompressZIPPartition inspects a ZIP archive via archive/zip, compresses beneficial unencrypted
// zip.Store (method 0) payloads with Zstd, and covers all bytes [0..len) without gaps or overlaps.
func CompressZIPPartition(ctx context.Context, codecs *registry.Registry, r io.Reader, w io.Writer, level string) (contract.StageOutput, error) {
	zstdCodec, err := codecs.Get("zstd")
	if err != nil {
		return contract.StageOutput{}, fmt.Errorf("zip-partition requires zstd codec: %w", err)
	}

	orig, err := io.ReadAll(io.LimitReader(r, maxZIPPartitionSize+1))
	if err != nil {
		return contract.StageOutput{}, fmt.Errorf("read zip input: %w", err)
	}
	if int64(len(orig)) > maxZIPPartitionSize {
		return contract.StageOutput{}, fmt.Errorf("%w: zip exceeds %d byte partition ceiling", contract.ErrUnsupportedVariant, maxZIPPartitionSize)
	}
	if len(orig) < 22 || !bytes.HasPrefix(orig, []byte{0x50, 0x4B, 0x03, 0x04}) {
		return contract.StageOutput{}, fmt.Errorf("%w: not a valid ZIP archive", contract.ErrUnsupportedVariant)
	}

	zr, err := zip.NewReader(bytes.NewReader(orig), int64(len(orig)))
	if err != nil {
		return contract.StageOutput{}, fmt.Errorf("%w: parse ZIP central directory: %v", contract.ErrUnsupportedVariant, err)
	}

	useLvl := level
	if useLvl == "" || useLvl == "auto" {
		useLvl = "default"
	}

	type candSpan struct {
		start int
		end   int
	}
	var storeEntries []candSpan
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return contract.StageOutput{}, err
		}
		if f.Method != zip.Store || (f.Flags&0x1) != 0 {
			continue
		}
		if f.CompressedSize64 != f.UncompressedSize64 || f.CompressedSize64 < 64 {
			continue
		}
		off, derr := f.DataOffset()
		if derr != nil || off < 0 {
			continue
		}
		end := off + int64(f.CompressedSize64)
		if end > int64(len(orig)) {
			continue
		}
		storeEntries = append(storeEntries, candSpan{start: int(off), end: int(end)})
	}
	if len(storeEntries) == 0 {
		return contract.StageOutput{}, fmt.Errorf("%w: ZIP contains no unencrypted Store entries", contract.ErrUnsupportedVariant)
	}

	sort.Slice(storeEntries, func(i, j int) bool {
		return storeEntries[i].start < storeEntries[j].start
	})

	// Build exhaustive non-overlapping regions covering [0..len(orig)).
	var regions []zipSpan
	cursor := 0
	zstdStoreCount := 0
	for _, se := range storeEntries {
		if se.start < cursor {
			// Overlapping data offsets indicate malformed/polyglot ZIP; reject conservatively.
			return contract.StageOutput{}, fmt.Errorf("%w: overlapping ZIP entry offsets", contract.ErrUnsupportedVariant)
		}
		rawEntry := orig[se.start:se.end]
		var comp bytes.Buffer
		if _, cerr := zstdCodec.Compress(ctx, bytes.NewReader(rawEntry), &comp, registry.CompressOptions{Level: useLvl}); cerr == nil && comp.Len()+17 < len(rawEntry) {
			if se.start > cursor {
				regions = append(regions, zipSpan{start: cursor, end: se.start, kind: zipRegionRaw, stored: orig[cursor:se.start]})
			}
			regions = append(regions, zipSpan{start: se.start, end: se.end, kind: zipRegionZstd, stored: comp.Bytes()})
			zstdStoreCount++
			cursor = se.end
		}
	}
	if zstdStoreCount == 0 {
		return contract.StageOutput{}, fmt.Errorf("%w: no Store ZIP entries gained savings", contract.ErrUnsupportedVariant)
	}
	if cursor < len(orig) {
		regions = append(regions, zipSpan{start: cursor, end: len(orig), kind: zipRegionRaw, stored: orig[cursor:]})
	}
	if len(regions) == 0 || len(regions) > maxZIPRegionCount {
		return contract.StageOutput{}, fmt.Errorf("%w: ZIP region count %d out of bounds", contract.ErrUnsupportedVariant, len(regions))
	}

	var totalFramed int64 = 20
	for _, reg := range regions {
		totalFramed += 17 + int64(len(reg.stored))
	}
	if totalFramed >= int64(len(orig)) {
		return contract.StageOutput{}, fmt.Errorf("%w: zip-partition size (%d) >= original (%d)", contract.ErrUnsupportedVariant, totalFramed, len(orig))
	}

	var hdr [20]byte
	copy(hdr[0:8], []byte(zipPartitionMagic))
	binary.BigEndian.PutUint64(hdr[8:16], uint64(len(orig)))
	binary.BigEndian.PutUint32(hdr[16:20], uint32(len(regions)))
	if _, err := w.Write(hdr[:]); err != nil {
		return contract.StageOutput{}, err
	}

	var regHdr [17]byte
	for _, reg := range regions {
		regHdr[0] = reg.kind
		binary.BigEndian.PutUint64(regHdr[1:9], uint64(reg.end-reg.start))
		binary.BigEndian.PutUint64(regHdr[9:17], uint64(len(reg.stored)))
		if _, err := w.Write(regHdr[:]); err != nil {
			return contract.StageOutput{}, err
		}
		if _, err := w.Write(reg.stored); err != nil {
			return contract.StageOutput{}, err
		}
	}

	return contract.StageOutput{
		Engine:              CapabilityName,
		TransformationID:    CodecZIPPartition,
		Codec:               CodecZIPPartition,
		CodecVersion:        "1+" + zstdCodec.Version(),
		EncoderSettings:     map[string]string{"compressed_store_entries": strconv.Itoa(zstdStoreCount), "regions": strconv.Itoa(len(regions)), "level": useLvl},
		OutputFormat:        CodecZIPPartition,
		DecoderRequirements: zstdCodec.Version(),
	}, nil
}

// DecompressZIPPartition validates an IRISZIP1 frame and reconstructs exact original ZIP bytes.
func DecompressZIPPartition(ctx context.Context, codecs *registry.Registry, r io.Reader, w io.Writer, limits contract.DecodeLimits) error {
	zstdCodec, err := codecs.Get("zstd")
	if err != nil {
		return fmt.Errorf("zip-partition decode requires zstd codec: %w", err)
	}

	var hdr [20]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return fmt.Errorf("read zip-partition header: %w", err)
	}
	if string(hdr[0:8]) != zipPartitionMagic {
		return fmt.Errorf("invalid zip-partition magic %q", string(hdr[0:8]))
	}
	origSize := binary.BigEndian.Uint64(hdr[8:16])
	regCount := binary.BigEndian.Uint32(hdr[16:20])

	if origSize > maxZIPPartitionSize {
		return fmt.Errorf("zip-partition declared size (%d) exceeds ceiling (%d)", origSize, maxZIPPartitionSize)
	}
	if limits.MaxDecompressedBytes > 0 && origSize > uint64(limits.MaxDecompressedBytes) {
		return fmt.Errorf("zip-partition declared size (%d) exceeds DecodeLimits ceiling (%d)", origSize, limits.MaxDecompressedBytes)
	}
	if regCount == 0 || regCount > maxZIPRegionCount {
		return fmt.Errorf("invalid zip-partition region count %d", regCount)
	}

	var (
		totalOut uint64
		regHdr   [17]byte
	)
	for i := uint32(0); i < regCount; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := io.ReadFull(r, regHdr[:]); err != nil {
			return fmt.Errorf("read zip region %d header: %w", i, err)
		}
		kind := regHdr[0]
		origLen := binary.BigEndian.Uint64(regHdr[1:9])
		storedLen := binary.BigEndian.Uint64(regHdr[9:17])

		if storedLen > maxZIPPartitionSize || origLen > origSize-totalOut {
			return fmt.Errorf("zip region %d bounds exceeded", i)
		}

		payloadReader := io.LimitReader(r, int64(storedLen))
		cw := &countingLimitWriter{dst: w, limit: int64(origLen)}

		switch kind {
		case zipRegionRaw:
			if storedLen != origLen {
				return fmt.Errorf("raw zip region %d length mismatch", i)
			}
			if _, err := io.Copy(cw, payloadReader); err != nil {
				return fmt.Errorf("copy raw zip region %d: %w", i, err)
			}
		case zipRegionZstd:
			if err := zstdCodec.Decompress(ctx, payloadReader, cw, registry.Limits{
				MaxDecompressedBytes: int64(origLen),
				MaxDecoderWindow:     limits.MaxDecoderWindow,
			}); err != nil {
				return fmt.Errorf("decompress zstd zip region %d: %w", i, err)
			}
		default:
			return fmt.Errorf("unknown zip region kind %d", kind)
		}

		if uint64(cw.written) != origLen {
			return fmt.Errorf("zip region %d byte count mismatch: wrote %d, want %d", i, cw.written, origLen)
		}
		totalOut += origLen
	}

	if totalOut != origSize {
		return fmt.Errorf("zip-partition reconstructed bytes %d != declared %d", totalOut, origSize)
	}
	var trailing [1]byte
	if n, err := r.Read(trailing[:]); n > 0 || (err != nil && err != io.EOF) {
		return fmt.Errorf("unexpected trailing bytes after zip-partition stream")
	}
	return nil
}
