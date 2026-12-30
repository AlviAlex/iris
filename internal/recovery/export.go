package recovery

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// ExportedEntry records exact unencoded original-file verification metadata for an exported object.
type ExportedEntry struct {
	ObjectID         string `json:"object_id"`
	LogicalKey       string `json:"logical_key"`
	RelativePath     string `json:"relative_path"`
	OriginalFilename string `json:"original_filename"`
	OriginalSize     int64  `json:"original_size"`
	OriginalSHA256   string `json:"original_sha256"`
	SourceEngine     string `json:"source_engine"`
	SourceCodec      string `json:"source_codec"`
}

// ExportManifest lists every exported raw original file in a portable zero-lock-in bundle.
type ExportManifest struct {
	SchemaVersion      string          `json:"schema_version"`
	CreatedAt          time.Time       `json:"created_at"`
	ExportedObjects    int             `json:"exported_objects"`
	TotalOriginalBytes int64           `json:"total_original_bytes"`
	Entries            []ExportedEntry `json:"entries"`
}

// ExportBundleReport summarizes a completed bundle export operation.
type ExportBundleReport struct {
	OutputDir          string `json:"output_dir"`
	ExportedObjects    int    `json:"exported_objects"`
	TotalOriginalBytes int64  `json:"total_original_bytes"`
	ExportManifestPath string `json:"export_manifest_path"`
}

// SafeExportRelPath converts arbitrary user logical keys into a strictly contained forward-slash
// path beneath "files/" with zero directory traversal ("..") or Windows drive escape risk.
func SafeExportRelPath(objectID, logicalKey, fallbackName string) string {
	raw := strings.ReplaceAll(logicalKey, "\\", "/")
	var safeParts []string
	for _, part := range strings.Split(raw, "/") {
		part = strings.TrimSpace(part)
		if part == "" || part == "." || part == ".." || strings.Contains(part, ":") {
			continue
		}
		clean := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
				return r
			case r == '.' || r == '-' || r == '_':
				return r
			default:
				return '_'
			}
		}, part)
		if clean != "" && clean != "." && clean != ".." {
			safeParts = append(safeParts, clean)
		}
	}
	if len(safeParts) == 0 {
		name := filepath.Base(strings.TrimSpace(fallbackName))
		if name == "" || name == "." || name == ".." {
			name = "object.bin"
		}
		safeParts = []string{objectID, name}
	}
	// Guarantee uniqueness per logical object ID prefix to prevent filename collisions on export.
	joined := path.Join(append([]string{"files", objectID}, safeParts...)...)
	return joined
}

// ResolveContainedExportPath joins baseDir and relPath while enforcing strict containment inside baseDir.
func ResolveContainedExportPath(baseDir, relPath string) (string, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absBase, filepath.FromSlash(relPath))
	relCheck, err := filepath.Rel(absBase, target)
	if err != nil {
		return "", err
	}
	if relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) || filepath.IsAbs(relCheck) {
		return "", fmt.Errorf("export path %q escapes target directory %q", relPath, absBase)
	}
	return target, nil
}

// VerifyExportBundle independently verifies every exported raw file on disk against export_manifest.json
// using streaming SHA-256 verification and strict path containment.
func VerifyExportBundle(exportDir string) (ExportManifest, error) {
	manPath, err := ResolveContainedExportPath(exportDir, "export_manifest.json")
	if err != nil {
		return ExportManifest{}, err
	}
	rawMan, err := os.ReadFile(manPath)
	if err != nil {
		return ExportManifest{}, fmt.Errorf("read export manifest: %w", err)
	}
	var m ExportManifest
	if err := json.Unmarshal(rawMan, &m); err != nil {
		return ExportManifest{}, fmt.Errorf("decode export manifest: %w", err)
	}
	if len(m.Entries) != m.ExportedObjects {
		return ExportManifest{}, fmt.Errorf("export manifest count mismatch: header=%d entries=%d", m.ExportedObjects, len(m.Entries))
	}

	var total int64
	for _, e := range m.Entries {
		target, err := ResolveContainedExportPath(exportDir, e.RelativePath)
		if err != nil {
			return ExportManifest{}, err
		}
		f, err := os.Open(target)
		if err != nil {
			return ExportManifest{}, fmt.Errorf("open exported file %s (%s): %w", e.ObjectID, e.RelativePath, err)
		}
		h := sha256.New()
		n, copyErr := io.Copy(h, f)
		closeErr := f.Close()
		if copyErr != nil {
			return ExportManifest{}, fmt.Errorf("hash exported file %s: %w", e.RelativePath, copyErr)
		}
		if closeErr != nil {
			return ExportManifest{}, closeErr
		}
		if n != e.OriginalSize {
			return ExportManifest{}, fmt.Errorf("exported file %s size mismatch: got %d, want %d", e.RelativePath, n, e.OriginalSize)
		}
		gotSHA := hex.EncodeToString(h.Sum(nil))
		if gotSHA != e.OriginalSHA256 {
			return ExportManifest{}, fmt.Errorf("exported file %s SHA-256 mismatch: got %s, want %s", e.RelativePath, gotSHA, e.OriginalSHA256)
		}
		total += n
	}
	if total != m.TotalOriginalBytes {
		return ExportManifest{}, fmt.Errorf("export total bytes mismatch: got %d, want %d", total, m.TotalOriginalBytes)
	}
	return m, nil
}

