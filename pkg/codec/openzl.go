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

var openZLMagic = []byte{'O', 'Z', 'L', '1'} // OpenZL Version 1 Magic

// OpenZLCodec handles high-ratio structured, tabular, and binary data compression.
type OpenZLCodec struct {
	blockSize int
}

// NewOpenZLCodec constructs a new OpenZL codec.
func NewOpenZLCodec() *OpenZLCodec {
	return &OpenZLCodec{
		blockSize: 128 * 1024, // 128 KiB progressive streaming blocks
	}
}

func (c *OpenZLCodec) ID() router.CodecID {
	return router.CodecOpenZL
}

// Encode compresses raw stream progressively into OpenZL framing.
func (c *OpenZLCodec) Encode(ctx context.Context, r io.Reader, w io.Writer, opts router.CodecOptions) error {
	// 1. Write Header: Magic (4 bytes) + Level (1 byte)
	if _, err := w.Write(openZLMagic); err != nil {
		return fmt.Errorf("failed to write OpenZL magic: %w", err)
	}

	level := opts.Level
	if level < 1 || level > 9 {
		level = flate.DefaultCompression
	}
	if err := binary.Write(w, binary.BigEndian, uint8(level)); err != nil {
		return fmt.Errorf("failed to write OpenZL level: %w", err)
	}

	rawBuf := make([]byte, c.blockSize)
	var compBuf bytes.Buffer

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		n, err := io.ReadFull(r, rawBuf)
		if n > 0 {
			compBuf.Reset()
			fw, err := flate.NewWriter(&compBuf, level)
			if err != nil {
				return fmt.Errorf("failed to initialize flate writer: %w", err)
			}
			if _, err := fw.Write(rawBuf[:n]); err != nil {
				return fmt.Errorf("failed compressing block: %w", err)
			}
			if err := fw.Close(); err != nil {
				return fmt.Errorf("failed closing flate block: %w", err)
			}

			compressed := compBuf.Bytes()

			// Incompressibility protection: if compression expanded the block, store RAW
			if len(compressed) >= n {
				// compLen = 0 with rawLen > 0 signals an uncompressed RAW block
				if err := binary.Write(w, binary.BigEndian, uint32(0)); err != nil {
					return err
				}
				if err := binary.Write(w, binary.BigEndian, uint32(n)); err != nil {
					return err
				}
				if _, err := w.Write(rawBuf[:n]); err != nil {
					return err
				}
			} else {
				// Block header: [uint32 compressedLen, uint32 rawLen]
				if err := binary.Write(w, binary.BigEndian, uint32(len(compressed))); err != nil {
					return err
				}
				if err := binary.Write(w, binary.BigEndian, uint32(n)); err != nil {
					return err
				}
				// Write compressed data
				if _, err := w.Write(compressed); err != nil {
					return err
				}
			}
		}

		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return fmt.Errorf("error reading raw input: %w", err)
		}
	}

	// Write EOF sentinel block (compressedLen = 0, rawLen = 0)
	if err := binary.Write(w, binary.BigEndian, uint32(0)); err != nil {
		return err
	}
	if err := binary.Write(w, binary.BigEndian, uint32(0)); err != nil {
		return err
	}

	return nil
}

// Decode decompresses an OpenZL framed bitstream back to original bytes.
func (c *OpenZLCodec) Decode(ctx context.Context, r io.Reader, w io.Writer) error {
	// 1. Verify Magic
	magic := make([]byte, 4)
	if _, err := io.ReadFull(r, magic); err != nil {
		return fmt.Errorf("failed reading OpenZL header: %w", err)
	}
	if !bytes.Equal(magic, openZLMagic) {
		return fmt.Errorf("invalid OpenZL magic header: %v", magic)
	}

	// 2. Read Level
	var level uint8
	if err := binary.Read(r, binary.BigEndian, &level); err != nil {
		return fmt.Errorf("failed reading OpenZL level: %w", err)
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		var compLen uint32
		var rawLen uint32

		if err := binary.Read(r, binary.BigEndian, &compLen); err != nil {
			return fmt.Errorf("failed reading block compressed length: %w", err)
		}
		if err := binary.Read(r, binary.BigEndian, &rawLen); err != nil {
			return fmt.Errorf("failed reading block raw length: %w", err)
		}

		// Sentinel EOF reached
		if compLen == 0 && rawLen == 0 {
			break
		}

		// Handle uncompressed RAW block
		if compLen == 0 && rawLen > 0 {
			written, err := io.CopyN(w, r, int64(rawLen))
			if err != nil {
				return fmt.Errorf("failed reading uncompressed block: %w", err)
			}
			if uint32(written) != rawLen {
				return fmt.Errorf("uncompressed read mismatch: expected %d, got %d", rawLen, written)
			}
			continue
		}

		compData := make([]byte, compLen)
		if _, err := io.ReadFull(r, compData); err != nil {
			return fmt.Errorf("failed reading block payload: %w", err)
		}

		fr := flate.NewReader(bytes.NewReader(compData))
		copied, err := io.Copy(w, fr)
		if err != nil {
			return fmt.Errorf("decompression error: %w", err)
		}
		_ = fr.Close()

		if uint32(copied) != rawLen {
			return fmt.Errorf("decompressed length mismatch: expected %d, got %d", rawLen, copied)
		}
	}

	return nil
}

