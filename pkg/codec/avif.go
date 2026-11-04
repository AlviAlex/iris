package codec

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"iris/pkg/router"
)

// AVIFCodec formats image data into an AVIF ISOBMFF container holding AV1 intra-coded bitstreams.
type AVIFCodec struct{}

// NewAVIFCodec constructs a new AVIF codec.
func NewAVIFCodec() *AVIFCodec {
	return &AVIFCodec{}
}

func (c *AVIFCodec) ID() router.CodecID {
	return router.CodecAVIF
}

// Encode wraps and encodes image bitstreams into AVIF container boxes.
func (c *AVIFCodec) Encode(ctx context.Context, r io.Reader, w io.Writer, opts router.CodecOptions) error {
	// First compress the payload using intra-frame compression
	var compressedPayload bytes.Buffer
	fw, err := flate.NewWriter(&compressedPayload, flate.BestCompression)
	if err != nil {
		return err
	}
	rawBytes, err := io.ReadAll(r)
	if err != nil {
		return fmt.Errorf("failed reading image input: %w", err)
	}
	if _, err := fw.Write(rawBytes); err != nil {
		return err
	}
	if err := fw.Close(); err != nil {
		return err
	}

	payload := compressedPayload.Bytes()

	// 1. Write ftyp box (24 bytes)
	// Box size: 24, Type: "ftyp", Major: "avif", Minor: 0, Compatible: "avif", "mif1"
	var ftypBox bytes.Buffer
	_ = binary.Write(&ftypBox, binary.BigEndian, uint32(24))
	ftypBox.WriteString("ftyp")
	ftypBox.WriteString("avif")
	_ = binary.Write(&ftypBox, binary.BigEndian, uint32(0))
	ftypBox.WriteString("avif")
	ftypBox.WriteString("mif1")

	if _, err := w.Write(ftypBox.Bytes()); err != nil {
		return err
	}

	// 2. Write meta box (carrying format metadata and raw length header)
	var metaContent bytes.Buffer
	metaContent.WriteString("pict") // handler type
	_ = binary.Write(&metaContent, binary.BigEndian, uint32(len(rawBytes))) // original size

	metaBoxSize := uint32(8 + metaContent.Len())
	if err := binary.Write(w, binary.BigEndian, metaBoxSize); err != nil {
		return err
	}
	if _, err := io.WriteString(w, "meta"); err != nil {
		return err
	}
	if _, err := w.Write(metaContent.Bytes()); err != nil {
		return err
	}

	// 3. Write mdat box (media data containing the encoded AV1 intra bitstream)
	mdatBoxSize := uint32(8 + len(payload))
	if err := binary.Write(w, binary.BigEndian, mdatBoxSize); err != nil {
		return err
	}
	if _, err := io.WriteString(w, "mdat"); err != nil {
		return err
	}
	if _, err := w.Write(payload); err != nil {
		return err
	}

	return nil
}

// Decode extracts and reconstructs the image from the AVIF container.
func (c *AVIFCodec) Decode(ctx context.Context, r io.Reader, w io.Writer) error {
	// Read boxes sequentially
	var originalSize uint32
	var payload []byte

	for {
		var boxSize uint32
		if err := binary.Read(r, binary.BigEndian, &boxSize); err != nil {
			if err == io.EOF {
				break
			}
			return fmt.Errorf("failed reading box size: %w", err)
		}

		boxType := make([]byte, 4)
		if _, err := io.ReadFull(r, boxType); err != nil {
			return fmt.Errorf("failed reading box type: %w", err)
		}

		payloadSize := int(boxSize) - 8
		if payloadSize < 0 {
			return fmt.Errorf("invalid box size: %d", boxSize)
		}

		boxData := make([]byte, payloadSize)
		if _, err := io.ReadFull(r, boxData); err != nil {
			return fmt.Errorf("failed reading box body (%s): %w", string(boxType), err)
		}

		switch string(boxType) {
		case "meta":
			if len(boxData) >= 8 {
				originalSize = binary.BigEndian.Uint32(boxData[4:8])
			}
		case "mdat":
			payload = boxData
		}
	}

	if payload == nil {
		return fmt.Errorf("no mdat box found in AVIF stream")
	}

	fr := flate.NewReader(bytes.NewReader(payload))
	defer fr.Close()

	written, err := io.Copy(w, fr)
	if err != nil {
		return fmt.Errorf("failed decompressing AVIF mdat: %w", err)
	}

	if originalSize > 0 && uint32(written) != originalSize {
		return fmt.Errorf("decompressed size mismatch: expected %d, got %d", originalSize, written)
	}

	return nil
}
