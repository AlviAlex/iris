package video

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"iris/internal/engines/contract"
)

const (
	CodecV1Partition   = "v1-partition"
	CodecV1Version     = "iris-v1-splice-1.0"
	v1EnvelopeMagic    = "IRISV1SP"
	maxSpliceHeaderLen = 8 << 20  // 8 MiB ceiling for serialized splice map metadata
	maxV1BufferedBytes = 64 << 20 // 64 MiB ceiling for single-stream container partitioning
	minCompressBoxSize = 128      // Avoid Zstd framing bloat on tiny metadata atoms
)

// RegionClass classifies a non-overlapping byte partition inside a supported video container.
type RegionClass string

const (
	RegionHeader   RegionClass = "container_header"
	RegionMetadata RegionClass = "metadata"
	RegionIndex    RegionClass = "index_table"
	RegionPadding  RegionClass = "padding"
	RegionMedia    RegionClass = "media_payload"
	RegionOpaque   RegionClass = "unknown_opaque"
)

// PartitionRegion records both original and stored offsets/lengths for an exact non-overlapping byte span.
// CRITICAL: Decoders MUST slice compressed payloads using StoredLength, NEVER OriginalLength.
type PartitionRegion struct {
	RegionOrder    int               `json:"region_order"`
	RegionClass    RegionClass       `json:"region_class"`
	ContainerTag   string            `json:"container_tag,omitempty"`
	OriginalOffset int64             `json:"original_offset"`
	OriginalLength int64             `json:"original_length"`
	StoredOffset   int64             `json:"stored_offset"`
	StoredLength   int64             `json:"stored_length"`
	CodecID        string            `json:"codec_id"`
	CodecVersion   string            `json:"codec_version"`
	CodecSettings  map[string]string `json:"codec_settings,omitempty"`
	OriginalSHA256 string            `json:"original_sha256"`
	StoredSHA256   string            `json:"stored_sha256"`
}

// SpliceMap describes a complete, exhaustive, non-overlapping V1 partition of an original video file.
type SpliceMap struct {
	SchemaVersion      string            `json:"schema_version"`
	ContainerFormat    string            `json:"container_format"`
	OriginalSize       int64             `json:"original_size"`
	OriginalSHA256     string            `json:"original_sha256"`
	StoredPayloadBytes int64             `json:"stored_payload_bytes"`
	Regions            []PartitionRegion `json:"regions"`
}

// ValidatePartition enforces V1 invariants: contiguous coverage of [0..origSize),
// zero gaps, zero overlaps, zero parent/child duplicated ranges, and valid stored slices.
func ValidatePartition(origSize int64, regions []PartitionRegion) error {
	if origSize < 0 {
		return fmt.Errorf("invalid negative original size %d", origSize)
	}
	if len(regions) == 0 && origSize > 0 {
		return fmt.Errorf("empty partition for non-empty object (%d bytes)", origSize)
	}
	var cursor int64
	var storedCursor int64
	for i, reg := range regions {
		if reg.RegionOrder != i {
			return fmt.Errorf("region order mismatch at index %d: got %d", i, reg.RegionOrder)
		}
		if reg.OriginalLength <= 0 {
			return fmt.Errorf("region %d has non-positive original length %d", i, reg.OriginalLength)
		}
		if reg.OriginalOffset != cursor {
			if reg.OriginalOffset < cursor {
				return fmt.Errorf("partition overlap at region %d: offset %d < cursor %d", i, reg.OriginalOffset, cursor)
			}
			return fmt.Errorf("partition gap at region %d: offset %d != cursor %d", i, reg.OriginalOffset, cursor)
		}
		if reg.StoredLength < 0 || reg.StoredOffset < 0 {
			return fmt.Errorf("region %d has negative stored offset/length", i)
		}
		if reg.StoredOffset != storedCursor {
			return fmt.Errorf("region %d stored offset %d does not match sequential cursor %d", i, reg.StoredOffset, storedCursor)
		}
		if reg.CodecID == "" {
			return fmt.Errorf("region %d missing codec_id", i)
		}
		cursor += reg.OriginalLength
		storedCursor += reg.StoredLength
	}
	if cursor != origSize {
		return fmt.Errorf("incomplete partition coverage: covered %d bytes, expected %d", cursor, origSize)
	}
	return nil
}

// PlannedSpan represents a raw top-level parsed range emitted by a container scanner before compression.
type PlannedSpan struct {
	Class        RegionClass
	Tag          string
	Offset       int64
	Length       int64
	Compressible bool
}

// CompressV1Partition scans container layout conservatively, compresses only safe metadata/index/padding spans,
// keeps media payloads and unknown chunks strictly opaque, and writes a self-framing IRISV1SP stream.
func CompressV1Partition(
	ctx context.Context,
	codecs *registry.Registry,
	raw []byte,
	containerFormat string,
	spans []PlannedSpan,
	level string,
) (bytes.Buffer, SpliceMap, error) {
	var out bytes.Buffer
	origSum := sha256.Sum256(raw)

	var zstdImpl registry.Codec
	if c, err := codecs.Get("zstd"); err == nil {
		zstdImpl = c
	}

	var payloadBuf bytes.Buffer
	regions := make([]PartitionRegion, 0, len(spans))
	var storedCursor int64

	for idx, sp := range spans {
		if err := ctx.Err(); err != nil {
			return out, SpliceMap{}, err
		}
		if sp.Offset < 0 || sp.Length <= 0 || sp.Offset+sp.Length > int64(len(raw)) {
			return out, SpliceMap{}, fmt.Errorf("planned span %d out of bounds [%d..+%d] (len=%d)", idx, sp.Offset, sp.Length, len(raw))
		}
		origSlice := raw[sp.Offset : sp.Offset+sp.Length]
		origRegionSum := sha256.Sum256(origSlice)

		codecID := "none"
		codecVer := "1"
		var codecSettings map[string]string
		storedBytes := origSlice
		storedRegionSum := origRegionSum

		if sp.Compressible && sp.Length >= minCompressBoxSize && zstdImpl != nil {
			var comp bytes.Buffer
			params, cerr := zstdImpl.Compress(ctx, bytes.NewReader(origSlice), &comp, registry.CompressOptions{Level: level})
			if cerr == nil && int64(comp.Len()) < sp.Length {
				codecID = zstdImpl.Name()
				codecVer = zstdImpl.Version()
				codecSettings = params
				storedBytes = comp.Bytes()
				storedRegionSum = sha256.Sum256(storedBytes)
			}
		}

		storedLen := int64(len(storedBytes))
		regions = append(regions, PartitionRegion{
			RegionOrder:    idx,
			RegionClass:    sp.Class,
			ContainerTag:   sp.Tag,
			OriginalOffset: sp.Offset,
			OriginalLength: sp.Length,
			StoredOffset:   storedCursor,
			StoredLength:   storedLen,
			CodecID:        codecID,
			CodecVersion:   codecVer,
			CodecSettings:  codecSettings,
			OriginalSHA256: hex.EncodeToString(origRegionSum[:]),
			StoredSHA256:   hex.EncodeToString(storedRegionSum[:]),
		})
		payloadBuf.Write(storedBytes)
		storedCursor += storedLen
	}

	if err := ValidatePartition(int64(len(raw)), regions); err != nil {
		return out, SpliceMap{}, fmt.Errorf("partition invariant violation: %w", err)
	}

	smap := SpliceMap{
		SchemaVersion:      "1.0",
		ContainerFormat:    containerFormat,
		OriginalSize:       int64(len(raw)),
		OriginalSHA256:     hex.EncodeToString(origSum[:]),
		StoredPayloadBytes: storedCursor,
		Regions:            regions,
	}
	mapJSON, err := json.Marshal(smap)
	if err != nil {
		return out, SpliceMap{}, fmt.Errorf("marshal splice map: %w", err)
	}
	if len(mapJSON) > maxSpliceHeaderLen {
		return out, SpliceMap{}, fmt.Errorf("splice map metadata exceeds limit (%d bytes)", maxSpliceHeaderLen)
	}

	out.WriteString(v1EnvelopeMagic)
	var lenPrefix [4]byte
	binary.BigEndian.PutUint32(lenPrefix[:], uint32(len(mapJSON)))
	out.Write(lenPrefix[:])
	out.Write(mapJSON)
	out.Write(payloadBuf.Bytes())

	return out, smap, nil
}

// DecompressV1Partition validates the SpliceMap and reconstructs exact original bytes sequentially,
// slicing every region strictly by StoredLength and verifying per-region + total SHA-256 checksums.
func DecompressV1Partition(ctx context.Context, codecs *registry.Registry, r io.Reader, w io.Writer, limits contract.DecodeLimits) error {
	var header [12]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return fmt.Errorf("read v1 splice header: %w", err)
	}
	if string(header[:8]) != v1EnvelopeMagic {
		return fmt.Errorf("invalid v1 partition magic %q", string(header[:8]))
	}
	mapLen := binary.BigEndian.Uint32(header[8:12])
	if mapLen == 0 || mapLen > maxSpliceHeaderLen {
		return fmt.Errorf("invalid v1 splice map length %d", mapLen)
	}

	mapJSON := make([]byte, mapLen)
	if _, err := io.ReadFull(r, mapJSON); err != nil {
		return fmt.Errorf("read v1 splice map body: %w", err)
	}
	var smap SpliceMap
	if err := json.Unmarshal(mapJSON, &smap); err != nil {
		return fmt.Errorf("decode v1 splice map: %w", err)
	}

	if limits.MaxDecompressedBytes > 0 && smap.OriginalSize > limits.MaxDecompressedBytes {
		return fmt.Errorf("v1 partition original_size (%d) exceeds decode limit (%d)", smap.OriginalSize, limits.MaxDecompressedBytes)
	}
	if err := ValidatePartition(smap.OriginalSize, smap.Regions); err != nil {
		return fmt.Errorf("corrupt v1 splice map rejected: %w", err)
	}

	fullHasher := sha256.New()
	var totalWritten int64

	for _, reg := range smap.Regions {
		if err := ctx.Err(); err != nil {
			return err
		}

		// Read STRICTLY reg.StoredLength bytes (never OriginalLength!).
		storedLimReader := io.LimitReader(r, reg.StoredLength)
		storedHasher := sha256.New()
		storedTee := io.TeeReader(storedLimReader, storedHasher)

		origRegionHasher := sha256.New()
		dst := io.MultiWriter(w, fullHasher, origRegionHasher)

		if reg.CodecID == "none" {
			copied, err := registry.CopyCtx(ctx, dst, storedTee)
			if err != nil {
				return fmt.Errorf("copy opaque region %d: %w", reg.RegionOrder, err)
			}
			if copied != reg.StoredLength || copied != reg.OriginalLength {
				return fmt.Errorf("opaque region %d byte mismatch: copied=%d stored=%d orig=%d",
					reg.RegionOrder, copied, reg.StoredLength, reg.OriginalLength)
			}
		} else {
			c, err := codecs.Get(reg.CodecID)
			if err != nil {
				return fmt.Errorf("lookup codec %q for region %d: %w", reg.CodecID, reg.RegionOrder, err)
			}
			// Stream compressed region directly via bounded StoredLength reader and bounded output counter (O(1) RAM).
			storedCount := &byteCounter{}
			storedReader := io.TeeReader(storedTee, storedCount)
			decCount := &byteCounter{}
			regionDst := io.MultiWriter(dst, decCount)

			if err := c.Decompress(ctx, storedReader, regionDst, registry.Limits{
				MaxDecompressedBytes: reg.OriginalLength,
				MaxDecoderWindow:     limits.MaxDecoderWindow,
			}); err != nil {
				return fmt.Errorf("decompress region %d (%s): %w", reg.RegionOrder, reg.CodecID, err)
			}
			if _, drainErr := io.Copy(io.Discard, storedReader); drainErr != nil {
				return fmt.Errorf("drain stored region %d: %w", reg.RegionOrder, drainErr)
			}
			if storedCount.n != reg.StoredLength {
				return fmt.Errorf("region %d truncated compressed slice: read %d, want %d", reg.RegionOrder, storedCount.n, reg.StoredLength)
			}
			if decCount.n != reg.OriginalLength {
				return fmt.Errorf("region %d decoded length %d != expected original_length %d",
					reg.RegionOrder, decCount.n, reg.OriginalLength)
			}
		}

		if hex.EncodeToString(storedHasher.Sum(nil)) != reg.StoredSHA256 {
			return fmt.Errorf("region %d stored SHA-256 mismatch", reg.RegionOrder)
		}
		if hex.EncodeToString(origRegionHasher.Sum(nil)) != reg.OriginalSHA256 {
			return fmt.Errorf("region %d reconstructed original SHA-256 mismatch", reg.RegionOrder)
		}

		totalWritten += reg.OriginalLength
		if limits.MaxDecompressedBytes > 0 && totalWritten > limits.MaxDecompressedBytes {
			return fmt.Errorf("v1 partition reconstruction exceeded output limit (%d bytes)", limits.MaxDecompressedBytes)
		}
	}

	if totalWritten != smap.OriginalSize {
		return fmt.Errorf("v1 total reconstructed bytes (%d) != expected original size (%d)", totalWritten, smap.OriginalSize)
	}
	if smap.OriginalSHA256 != "" && hex.EncodeToString(fullHasher.Sum(nil)) != smap.OriginalSHA256 {
		return fmt.Errorf("v1 reconstructed file SHA-256 mismatch")
	}
	return nil
}

type byteCounter struct {
	n int64
}

func (bc *byteCounter) Write(p []byte) (int, error) {
	bc.n += int64(len(p))
	return len(p), nil
}
