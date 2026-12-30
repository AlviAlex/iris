package generic

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"iris/internal/compression/registry"
	"iris/internal/engines/contract"
	imgengine "iris/internal/engines/image"
	"strconv"
)

const (
	// CodecPDFPartition performs bounded PDF stream-range partitioning, applying JPEG XL JBRD
	// to embedded DCTDecode JPEG streams and lossless Zstd to remaining non-JBRD regions.
	CodecPDFPartition = "pdf-partition"

	pdfPartitionMagic   = "IRISPDF1"
	maxPDFPartitionSize = 128 << 20 // 128 MiB buffered partition ceiling
	maxPDFStreams       = 16384
	maxPDFRegionCount   = 65536
)

const (
	pdfRegionRaw  uint8 = 0
	pdfRegionZstd uint8 = 1
	pdfRegionJBRD uint8 = 2
)

type pdfSpan struct {
	start  int
	end    int
	kind   uint8
	stored []byte
}

// CompressPDFPartition reads a PDF stream within bounded memory limits, identifies embedded
// /DCTDecode JPEG streams eligible for byte-exact JPEG XL JBRD compression, compresses
// remaining segments with Zstd when beneficial, and writes a self-contained IRISPDF1 frame.
func CompressPDFPartition(ctx context.Context, codecs *registry.Registry, jbrd imgengine.JBRDToolPaths, r io.Reader, w io.Writer, level string) (contract.StageOutput, error) {
	if !jbrd.Available() {
		return contract.StageOutput{}, fmt.Errorf("%w: %v", contract.ErrUnsupportedVariant, imgengine.ErrJBRDUnavailable)
	}
	zstdCodec, err := codecs.Get("zstd")
	if err != nil {
		return contract.StageOutput{}, fmt.Errorf("pdf-partition requires zstd codec: %w", err)
	}

	orig, err := io.ReadAll(io.LimitReader(r, maxPDFPartitionSize+1))
	if err != nil {
		return contract.StageOutput{}, fmt.Errorf("read pdf input: %w", err)
	}
	if int64(len(orig)) > maxPDFPartitionSize {
		return contract.StageOutput{}, fmt.Errorf("%w: pdf exceeds %d byte partition ceiling", contract.ErrUnsupportedVariant, maxPDFPartitionSize)
	}
	if len(orig) < 8 || !bytes.HasPrefix(orig, []byte("%PDF-")) {
		return contract.StageOutput{}, fmt.Errorf("%w: invalid PDF header", contract.ErrUnsupportedVariant)
	}
	if hasPDFEncryptMarker(orig) {
		return contract.StageOutput{}, fmt.Errorf("%w: encrypted PDF retained as identity", contract.ErrUnsupportedVariant)
	}

	jbrdSpans, err := findCompressiblePDFJPEGSpans(ctx, jbrd, orig)
	if err != nil {
		return contract.StageOutput{}, err
	}
	if len(jbrdSpans) == 0 {
		return contract.StageOutput{}, fmt.Errorf("%w: no JBRD-beneficial /DCTDecode JPEG streams found in PDF", contract.ErrUnsupportedVariant)
	}

	// Build exhaustive contiguous non-overlapping regions covering [0..len(orig)).
	var regions []pdfSpan
	cursor := 0
	for _, sp := range jbrdSpans {
		if sp.start > cursor {
			reg, rerr := buildNonJBRDRegion(ctx, zstdCodec, level, orig[cursor:sp.start], cursor, sp.start)
			if rerr != nil {
				return contract.StageOutput{}, rerr
			}
			regions = append(regions, reg)
		}
		regions = append(regions, sp)
		cursor = sp.end
	}
	if cursor < len(orig) {
		reg, rerr := buildNonJBRDRegion(ctx, zstdCodec, level, orig[cursor:], cursor, len(orig))
		if rerr != nil {
			return contract.StageOutput{}, rerr
		}
		regions = append(regions, reg)
	}
	if len(regions) == 0 || len(regions) > maxPDFRegionCount {
		return contract.StageOutput{}, fmt.Errorf("%w: PDF region count %d out of bounds", contract.ErrUnsupportedVariant, len(regions))
	}

	// Verify complete framed output size strictly beats original before emitting.
	var totalFramed int64 = 8 + 8 + 4
	for _, reg := range regions {
		totalFramed += 1 + 8 + 8 + int64(len(reg.stored))
	}
	if totalFramed >= int64(len(orig)) {
		return contract.StageOutput{}, fmt.Errorf("%w: pdf-partition framed size (%d) >= original (%d)", contract.ErrUnsupportedVariant, totalFramed, len(orig))
	}

	var hdr [20]byte
	copy(hdr[0:8], []byte(pdfPartitionMagic))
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
		TransformationID:    CodecPDFPartition,
		Codec:               CodecPDFPartition,
		CodecVersion:        "1+" + zstdCodec.Version() + "+" + jbrd.Version(),
		EncoderSettings:     map[string]string{"jbrd_streams": strconv.Itoa(len(jbrdSpans)), "regions": strconv.Itoa(len(regions)), "level": level},
		OutputFormat:        CodecPDFPartition,
		DecoderRequirements: zstdCodec.Version() + "+" + jbrd.Version(),
	}, nil
}

// DecompressPDFPartition validates an IRISPDF1 frame and reconstructs exact original PDF bytes.
func DecompressPDFPartition(ctx context.Context, codecs *registry.Registry, jbrd imgengine.JBRDToolPaths, r io.Reader, w io.Writer, limits contract.DecodeLimits) error {
	zstdCodec, err := codecs.Get("zstd")
	if err != nil {
		return fmt.Errorf("pdf-partition decode requires zstd codec: %w", err)
	}

	var hdr [20]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return fmt.Errorf("read pdf-partition header: %w", err)
	}
	if string(hdr[0:8]) != pdfPartitionMagic {
		return fmt.Errorf("invalid pdf-partition magic %q", string(hdr[0:8]))
	}
	origSize := binary.BigEndian.Uint64(hdr[8:16])
	regCount := binary.BigEndian.Uint32(hdr[16:20])

	if origSize > maxPDFPartitionSize {
		return fmt.Errorf("pdf-partition declared size (%d) exceeds ceiling (%d)", origSize, maxPDFPartitionSize)
	}
	if limits.MaxDecompressedBytes > 0 && origSize > uint64(limits.MaxDecompressedBytes) {
		return fmt.Errorf("pdf-partition declared size (%d) exceeds DecodeLimits ceiling (%d)", origSize, limits.MaxDecompressedBytes)
	}
	if regCount == 0 || regCount > maxPDFRegionCount {
		return fmt.Errorf("invalid pdf-partition region count %d", regCount)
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
			return fmt.Errorf("read pdf region %d header: %w", i, err)
		}
		kind := regHdr[0]
		origLen := binary.BigEndian.Uint64(regHdr[1:9])
		storedLen := binary.BigEndian.Uint64(regHdr[9:17])

		if storedLen > maxPDFPartitionSize || origLen > origSize-totalOut {
			return fmt.Errorf("pdf region %d bounds exceeded (origLen=%d storedLen=%d remaining=%d)", i, origLen, storedLen, origSize-totalOut)
		}

		payloadReader := io.LimitReader(r, int64(storedLen))
		cw := &countingLimitWriter{dst: w, limit: int64(origLen)}

		switch kind {
		case pdfRegionRaw:
			if storedLen != origLen {
				return fmt.Errorf("raw pdf region %d storedLen=%d != origLen=%d", i, storedLen, origLen)
			}
			if _, err := io.Copy(cw, payloadReader); err != nil {
				return fmt.Errorf("copy raw pdf region %d: %w", i, err)
			}
		case pdfRegionZstd:
			if err := zstdCodec.Decompress(ctx, payloadReader, cw, registry.Limits{
				MaxDecompressedBytes: int64(origLen),
				MaxDecoderWindow:     limits.MaxDecoderWindow,
			}); err != nil {
				return fmt.Errorf("decompress zstd pdf region %d: %w", i, err)
			}
		case pdfRegionJBRD:
			if !jbrd.Available() {
				return fmt.Errorf("cannot decode JBRD pdf region %d: %w", i, imgengine.ErrJBRDUnavailable)
			}
			if err := jbrd.DecompressJBRD(ctx, payloadReader, cw, int64(origLen)); err != nil {
				return fmt.Errorf("decompress JBRD pdf region %d: %w", i, err)
			}
		default:
			return fmt.Errorf("unknown pdf region kind %d", kind)
		}

		if uint64(cw.written) != origLen {
			return fmt.Errorf("pdf region %d byte count mismatch: wrote %d, want %d", i, cw.written, origLen)
		}
		totalOut += origLen
	}

	if totalOut != origSize {
		return fmt.Errorf("pdf-partition total reconstructed bytes %d != declared %d", totalOut, origSize)
	}

	var trailing [1]byte
	n, err := r.Read(trailing[:])
	if n > 0 || (err != nil && err != io.EOF) {
		return fmt.Errorf("unexpected trailing bytes or read error after pdf-partition stream (n=%d err=%v)", n, err)
	}
	return nil
}

type countingLimitWriter struct {
	dst     io.Writer
	limit   int64
	written int64
}

func (c *countingLimitWriter) Write(p []byte) (int, error) {
	if c.written+int64(len(p)) > c.limit {
		return 0, fmt.Errorf("region decompressed output exceeded declared length (%d)", c.limit)
	}
	n, err := c.dst.Write(p)
	c.written += int64(n)
	return n, err
}

func hasPDFEncryptMarker(data []byte) bool {
	head := data
	if len(head) > 16384 {
		head = head[:16384]
	}
	if bytes.Contains(head, []byte("/Encrypt")) {
		return true
	}
	if len(data) > 16384 {
		tailStart := len(data) - 32768
		if tailStart < 0 {
			tailStart = 0
		}
		if bytes.Contains(data[tailStart:], []byte("/Encrypt")) {
			return true
		}
	}
	return false
}

func buildNonJBRDRegion(ctx context.Context, zstdCodec registry.Codec, level string, raw []byte, start, end int) (pdfSpan, error) {
	if len(raw) >= 64 {
		var comp bytes.Buffer
		useLvl := level
		if useLvl == "" || useLvl == "auto" {
			useLvl = "default"
		}
		if _, err := zstdCodec.Compress(ctx, bytes.NewReader(raw), &comp, registry.CompressOptions{Level: useLvl}); err == nil {
			if comp.Len() < len(raw) {
				return pdfSpan{start: start, end: end, kind: pdfRegionZstd, stored: comp.Bytes()}, nil
			}
		}
	}
	return pdfSpan{start: start, end: end, kind: pdfRegionRaw, stored: raw}, nil
}

func findCompressiblePDFJPEGSpans(ctx context.Context, jbrd imgengine.JBRDToolPaths, data []byte) ([]pdfSpan, error) {
	var spans []pdfSpan
	pos := 0
	streamCount := 0

	for pos < len(data) && streamCount < maxPDFStreams {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		idx := bytes.Index(data[pos:], []byte("stream"))
		if idx < 0 {
			break
		}
		kwPos := pos + idx
		afterKW := kwPos + len("stream")

		// Verify token boundaries for PDF `stream` keyword: preceded by whitespace/'>'/']' and followed by LF or CRLF.
		if kwPos > 0 && !isPDFDelimiterOrSpace(data[kwPos-1]) {
			pos = afterKW
			continue
		}
		var streamStart int
		if afterKW+1 < len(data) && data[afterKW] == '\r' && data[afterKW+1] == '\n' {
			streamStart = afterKW + 2
		} else if afterKW < len(data) && data[afterKW] == '\n' {
			streamStart = afterKW + 1
		} else {
			pos = afterKW
			continue
		}

		streamCount++
		lookbackStart := kwPos - 2048
		if lookbackStart < 0 {
			lookbackStart = 0
		}
		dictSlice := data[lookbackStart:kwPos]

		streamEnd := -1
		nextSearchPos := streamStart

		// Prefer explicit direct /Length when valid, otherwise fall back conservatively to endstream search.
		if explicitLen, ok := parseDirectPDFLength(dictSlice); ok && explicitLen >= 0 && streamStart+explicitLen <= len(data) {
			candEnd := streamStart + explicitLen
			if matchesPDFEndstream(data, candEnd) {
				streamEnd = candEnd
				nextSearchPos = candEnd + len("endstream")
			}
		}
		if streamEnd < 0 {
			endIdx := bytes.Index(data[streamStart:], []byte("endstream"))
			if endIdx < 0 {
				break
			}
			streamEnd = streamStart + endIdx
			nextSearchPos = streamEnd + len("endstream")
		}

		if bytes.Contains(dictSlice, []byte("/DCTDecode")) && !bytes.Contains(dictSlice, []byte("/FlateDecode")) {
			if jpgStart, jpgEnd, ok := locateTrimmedJPEGInSpan(data, streamStart, streamEnd); ok {
				rawJPG := data[jpgStart:jpgEnd]
				info := imgengine.InspectJPEG(rawJPG, true)
				if info.Valid && info.JBRDEligible {
					var jxlBuf bytes.Buffer
					if err := jbrd.CompressJBRD(ctx, bytes.NewReader(rawJPG), &jxlBuf); err == nil {
						if jxlBuf.Len()+17 < len(rawJPG) {
							spans = append(spans, pdfSpan{
								start:  jpgStart,
								end:    jpgEnd,
								kind:   pdfRegionJBRD,
								stored: jxlBuf.Bytes(),
							})
						}
					}
				}
			}
		}

		pos = nextSearchPos
	}
	return spans, nil
}

func isPDFDelimiterOrSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '>' || b == ']'
}

func parseDirectPDFLength(dict []byte) (int, bool) {
	idx := bytes.LastIndex(dict, []byte("/Length"))
	if idx < 0 {
		return 0, false
	}
	rest := dict[idx+len("/Length"):]
	// Must be followed by PDF whitespace before value.
	if len(rest) == 0 || (rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\r' && rest[0] != '\n') {
		return 0, false
	}
	i := 0
	for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\r' || rest[i] == '\n') {
		i++
	}
	start := i
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i == start {
		return 0, false
	}
	// If followed by `<ws> <gen> R`, it is an indirect object reference, not an integer length.
	j := i
	for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t') {
		j++
	}
	if j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		return 0, false
	}
	n, err := strconv.Atoi(string(rest[start:i]))
	if err != nil {
		return 0, false
	}
	return n, true
}

func matchesPDFEndstream(data []byte, pos int) bool {
	if pos < len(data) && data[pos] == '\r' {
		pos++
	}
	if pos < len(data) && data[pos] == '\n' {
		pos++
	}
	return bytes.HasPrefix(data[pos:], []byte("endstream"))
}

func locateTrimmedJPEGInSpan(data []byte, start, end int) (int, int, bool) {
	s, e := start, end
	for s < e && (data[s] == '\r' || data[s] == '\n' || data[s] == ' ') {
		s++
	}
	for e > s && (data[e-1] == '\r' || data[e-1] == '\n') {
		e--
	}
	if e-s < 32 {
		return 0, 0, false
	}
	if data[s] != 0xFF || data[s+1] != 0xD8 || data[s+2] != 0xFF {
		return 0, 0, false
	}
	if data[e-2] != 0xFF || data[e-1] != 0xD9 {
		return 0, 0, false
	}
	return s, e, true
}

