package registry

import (
	"context"
	"fmt"
	"io"
	"sync"
)

// Limits enforces safety boundaries during decompression to prevent memory or disk exhaustion.
type Limits struct {
	MaxDecompressedBytes int64  // Hard ceiling on reconstructed output bytes (<= 0 uses codec default)
	MaxDecoderWindow     uint64 // Max decoder memory/window in bytes (0 uses codec default)
	Dictionary           []byte // Optional raw dictionary bytes required by dictionary-encoded frames
}

// CompressOptions configures a codec compression run.
type CompressOptions struct {
	Level      string            `json:"level,omitempty"`  // e.g. "fast", "default", "better", "best"
	Params     map[string]string `json:"params,omitempty"` // Codec-specific metadata
	Dictionary []byte            `json:"-"`                // Optional raw Zstd/codec dictionary bytes
}

// Codec defines the interchangeable contract every compression algorithm in IRIS must satisfy.
type Codec interface {
	// Name returns the canonical algorithm identifier (e.g., "zstd").
	Name() string

	// Version returns the exact codec implementation and version string recorded in manifests.
	Version() string

	// Compress reads raw bytes from r and writes compressed bytes to w.
	// It returns the resolved encoder parameters recorded in the representation manifest.
	Compress(ctx context.Context, r io.Reader, w io.Writer, opts CompressOptions) (map[string]string, error)

	// Decompress reads compressed bytes from r and writes exact original bytes to w within limits.
	Decompress(ctx context.Context, r io.Reader, w io.Writer, limits Limits) error
}

// Registry stores interchangeable Codec implementations keyed by codec name.
type Registry struct {
	mu     sync.RWMutex
	codecs map[string]Codec
}

// New creates an empty Codec Registry.
func New() *Registry {
	return &Registry{
		codecs: make(map[string]Codec),
	}
}

// Register adds a codec to the registry.
func (r *Registry) Register(c Codec) error {
	if c == nil || c.Name() == "" {
		return fmt.Errorf("cannot register nil or unnamed codec")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.codecs[c.Name()] = c
	return nil
}

// Get retrieves a codec by name.
func (r *Registry) Get(name string) (Codec, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.codecs[name]
	if !ok {
		return nil, fmt.Errorf("codec %q is not registered", name)
	}
	return c, nil
}

// List returns the names of all registered codecs.
func (r *Registry) List() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.codecs))
	for name := range r.codecs {
		out = append(out, name)
	}
	return out
}

// CopyCtx streams src to dst using a fixed 64 KiB buffer while honoring context cancellation.
func CopyCtx(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 64*1024)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			wn, werr := dst.Write(buf[:n])
			total += int64(wn)
			if werr != nil {
				return total, werr
			}
			if wn != n {
				return total, io.ErrShortWrite
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return total, nil
			}
			return total, rerr
		}
	}
}

