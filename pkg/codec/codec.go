package codec

import (
	"context"
	"fmt"
	"io"
	"iris/pkg/router"
)

// Codec defines the common interface for all IRIS compression and decompression engines.
type Codec interface {
	// ID returns the unique identifier for this codec.
	ID() router.CodecID

	// Encode reads raw uncompressed bytes from r and writes the encoded bitstream progressively to w.
	Encode(ctx context.Context, r io.Reader, w io.Writer, opts router.CodecOptions) error

	// Decode reads the encoded bitstream from r and writes the original uncompressed bytes to w.
	Decode(ctx context.Context, r io.Reader, w io.Writer) error
}

// Registry manages the set of available codecs.
type Registry struct {
	codecs map[router.CodecID]Codec
}

// NewDefaultRegistry creates a registry populated with the standard OpenZL, AVIF, and AV1 codecs.
func NewDefaultRegistry() *Registry {
	reg := &Registry{
		codecs: make(map[router.CodecID]Codec),
	}
	reg.Register(NewOpenZLCodec())
	reg.Register(NewAVIFCodec())
	reg.Register(NewAV1Codec())
	return reg
}

// Register adds or updates a codec in the registry.
func (reg *Registry) Register(c Codec) {
	reg.codecs[c.ID()] = c
}

// Get looks up a codec by its ID.
func (reg *Registry) Get(id router.CodecID) (Codec, error) {
	c, ok := reg.codecs[id]
	if !ok {
		return nil, fmt.Errorf("codec not supported: %s", id)
	}
	return c, nil
}
