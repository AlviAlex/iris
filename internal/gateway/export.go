package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"iris/internal/recovery"
	"os"
	"path/filepath"
	"time"
)

// ExportOriginalBundle reconstructs every active logical object through the verified inverse pipeline
// to raw unencoded original bytes under destDir and writes a SHA-256 verified export_manifest.json.
func (g *Gateway) ExportOriginalBundle(ctx context.Context, destDir string) (recovery.ExportBundleReport, error) {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return recovery.ExportBundleReport{}, fmt.Errorf("create export dir: %w", err)
	}

	objects, err := g.catalog.ListObjects(ctx)
	if err != nil {
		return recovery.ExportBundleReport{}, fmt.Errorf("list objects for export: %w", err)
	}

	entries := make([]recovery.ExportedEntry, 0, len(objects))
	var totalBytes int64

	for _, item := range objects {
		obj := item.LogicalObject
		summary, rc, err := g.OpenDownload(ctx, obj.ID)
		if err != nil {
			return recovery.ExportBundleReport{}, fmt.Errorf("open verified stream for object %s: %w", obj.ID, err)
		}

		relPath := recovery.SafeExportRelPath(obj.ID, obj.LogicalKey, obj.OriginalFilename)
		targetPath, err := recovery.ResolveContainedExportPath(destDir, relPath)
		if err != nil {
			_ = rc.Close()
			return recovery.ExportBundleReport{}, err
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			_ = rc.Close()
			return recovery.ExportBundleReport{}, err
		}

		outFile, err := os.Create(targetPath)
		if err != nil {
			_ = rc.Close()
			return recovery.ExportBundleReport{}, err
		}

		h := sha256.New()
		written, copyErr := io.Copy(io.MultiWriter(outFile, h), rc)
		closeFileErr := outFile.Close()
		closeReadErr := rc.Close()
		if copyErr != nil {
			return recovery.ExportBundleReport{}, fmt.Errorf("export object %s: %w", obj.ID, copyErr)
		}
		if closeFileErr != nil {
			return recovery.ExportBundleReport{}, closeFileErr
		}
		if closeReadErr != nil {
			return recovery.ExportBundleReport{}, fmt.Errorf("verify exported object %s stream: %w", obj.ID, closeReadErr)
		}

		rep := summary.ActiveRepresentation
		gotSHA := hex.EncodeToString(h.Sum(nil))
		if rep == nil || written != rep.OriginalSize || gotSHA != rep.OriginalSHA256 {
			return recovery.ExportBundleReport{}, fmt.Errorf("exported object %s integrity mismatch", obj.ID)
		}

		entries = append(entries, recovery.ExportedEntry{
			ObjectID:         obj.ID,
			LogicalKey:       obj.LogicalKey,
			RelativePath:     relPath,
			OriginalFilename: obj.OriginalFilename,
			OriginalSize:     written,
			OriginalSHA256:   gotSHA,
			SourceEngine:     rep.Engine,
			SourceCodec:      rep.Codec,
		})
		totalBytes += written
	}

	m := recovery.ExportManifest{
		SchemaVersion:      "1.0",
		CreatedAt:          time.Now().UTC(),
		ExportedObjects:    len(entries),
		TotalOriginalBytes: totalBytes,
		Entries:            entries,
	}
	rawMan, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return recovery.ExportBundleReport{}, err
	}
	manPath, err := recovery.ResolveContainedExportPath(destDir, "export_manifest.json")
	if err != nil {
		return recovery.ExportBundleReport{}, err
	}
	if err := os.WriteFile(manPath, rawMan, 0o644); err != nil {
		return recovery.ExportBundleReport{}, fmt.Errorf("write export_manifest.json: %w", err)
	}

	return recovery.ExportBundleReport{
		OutputDir:          destDir,
		ExportedObjects:    len(entries),
		TotalOriginalBytes: totalBytes,
		ExportManifestPath: manPath,
	}, nil
}

