package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iris/pkg/chunker"
	"os"
	"path/filepath"
	"sync"
)

// DiskCAS implements ObjectStore using the local filesystem with two-level content-addressable storage (CAS).
type DiskCAS struct {
	rootDir   string
	chunksDir string
	manDir    string
	mu        sync.RWMutex
}

// NewDiskCAS initializes or opens a content-addressed storage repository at rootDir.
func NewDiskCAS(rootDir string) (*DiskCAS, error) {
	if rootDir == "" {
		rootDir = ".iris_storage"
	}

	chunksDir := filepath.Join(rootDir, "chunks")
	manDir := filepath.Join(rootDir, "manifests")

	if err := os.MkdirAll(chunksDir, 0755); err != nil {
		return nil, fmt.Errorf("failed creating chunks directory: %w", err)
	}
	if err := os.MkdirAll(manDir, 0755); err != nil {
		return nil, fmt.Errorf("failed creating manifests directory: %w", err)
	}

	return &DiskCAS{
		rootDir:   rootDir,
		chunksDir: chunksDir,
		manDir:    manDir,
	}, nil
}

// chunkPath returns the nested filepath for a chunk hash (e.g. chunks/ab/abcdef123...).
func (s *DiskCAS) chunkPath(chunkID string) string {
	if len(chunkID) < 4 {
		return filepath.Join(s.chunksDir, chunkID)
	}
	subDir := chunkID[:2]
	return filepath.Join(s.chunksDir, subDir, chunkID)
}

// manifestPath returns the filepath for a manifest ID.
func (s *DiskCAS) manifestPath(manifestID string) string {
	return filepath.Join(s.manDir, fmt.Sprintf("%s.json", manifestID))
}

// PutChunk stores a chunk object using its content hash. If it already exists, write is skipped (deduplication).
func (s *DiskCAS) PutChunk(ctx context.Context, chunk *chunker.Chunk) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	targetPath := s.chunkPath(chunk.ID)

	// Check if already stored
	if _, err := os.Stat(targetPath); err == nil {
		return nil // Content deduplication: already exists!
	}

	if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		return fmt.Errorf("failed creating chunk parent dir: %w", err)
	}

	// Write atomically via temporary file
	tmpPath := fmt.Sprintf("%s.tmp", targetPath)
	if err := os.WriteFile(tmpPath, chunk.Data, 0644); err != nil {
		return fmt.Errorf("failed writing chunk temp file: %w", err)
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed committing chunk atomic write: %w", err)
	}

	return nil
}

// GetChunk reads chunk bytes by chunk ID.
func (s *DiskCAS) GetChunk(ctx context.Context, chunkID string) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	targetPath := s.chunkPath(chunkID)
	data, err := os.ReadFile(targetPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("chunk not found: %s", chunkID)
		}
		return nil, fmt.Errorf("failed reading chunk %s: %w", chunkID, err)
	}

	return data, nil
}

// HasChunk checks whether a chunk exists.
func (s *DiskCAS) HasChunk(ctx context.Context, chunkID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	targetPath := s.chunkPath(chunkID)
	_, err := os.Stat(targetPath)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// PutManifest persists a file manifest as JSON.
func (s *DiskCAS) PutManifest(ctx context.Context, manifest *FileManifest) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("failed serializing manifest: %w", err)
	}

	targetPath := s.manifestPath(manifest.ID)
	tmpPath := fmt.Sprintf("%s.tmp", targetPath)

	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return fmt.Errorf("failed writing manifest temp file: %w", err)
	}

	if err := os.Rename(tmpPath, targetPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed committing manifest atomic write: %w", err)
	}

	return nil
}

// GetManifest retrieves a manifest by its ID.
func (s *DiskCAS) GetManifest(ctx context.Context, manifestID string) (*FileManifest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	targetPath := s.manifestPath(manifestID)
	file, err := os.Open(targetPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("manifest not found: %s", manifestID)
		}
		return nil, fmt.Errorf("failed opening manifest: %w", err)
	}
	defer file.Close()

	data, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}

	var m FileManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("failed parsing manifest JSON: %w", err)
	}

	return &m, nil
}

// ListManifests lists all manifests found in the store.
func (s *DiskCAS) ListManifests(ctx context.Context) ([]*FileManifest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entries, err := os.ReadDir(s.manDir)
	if err != nil {
		return nil, fmt.Errorf("failed reading manifests dir: %w", err)
	}

	var manifests []*FileManifest
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		id := entry.Name()[:len(entry.Name())-5]
		m, err := s.GetManifest(ctx, id)
		if err == nil && m != nil {
			manifests = append(manifests, m)
		}
	}

	return manifests, nil
}
