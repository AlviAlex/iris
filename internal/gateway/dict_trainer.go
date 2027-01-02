package gateway

import (
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"iris/internal/catalog"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/detector"
	"strings"
	"sync"
	"time"
)

const (
	autoDictDefaultMinSamples = 5
	autoDictMaxSamples        = 16
	autoDictMaxObjectBytes    = 256 << 10
	autoDictMinSampleBytes    = 64
)

var dictTrainMu sync.Mutex

// MaybeAutoTrainDictionary trains an immutable Zstd dictionary for a textual format once at least
// autoDictDefaultMinSamples small/medium objects exist and no dictionary is registered yet.
func (g *Gateway) MaybeAutoTrainDictionary(ctx context.Context, format string) (*catalog.DictionaryRecord, error) {
	if !isAutoDictTextFormat(format) {
		return nil, nil
	}
	existing, err := g.catalog.GetLatestDictionaryForFormat(ctx, format)
	if err != nil || existing != nil {
		return existing, err
	}
	rec, err := g.TrainDictionaryForFormat(ctx, format, autoDictDefaultMinSamples, autoDictMaxObjectBytes)
	if err != nil {
		return nil, nil
	}
	return &rec, nil
}

// TrainDictionaryForFormat deterministically builds an immutable Zstd dictionary from verified stored objects
// of the specified text format, commits it with SHA-256 provenance, and registers it in SQLite.
func (g *Gateway) TrainDictionaryForFormat(ctx context.Context, format string, minSamples int, maxObjBytes int64) (catalog.DictionaryRecord, error) {
	dictTrainMu.Lock()
	defer dictTrainMu.Unlock()

	if minSamples <= 0 {
		minSamples = autoDictDefaultMinSamples
	}
	if maxObjBytes <= 0 || maxObjBytes > autoDictMaxObjectBytes {
		maxObjBytes = autoDictMaxObjectBytes
	}

	objs, err := g.catalog.ListObjectsFiltered(ctx, "", format)
	if err != nil {
		return catalog.DictionaryRecord{}, err
	}

	var samples [][]byte
	for _, item := range objs {
		if len(samples) >= autoDictMaxSamples {
			break
		}
		if item.ActiveRepresentation == nil {
			continue
		}
		sz := item.ActiveRepresentation.OriginalSize
		if sz < autoDictMinSampleBytes || sz > maxObjBytes {
			continue
		}
		var buf bytes.Buffer
		if _, err := g.Download(ctx, item.LogicalObject.ID, &buf); err != nil {
			continue
		}
		if buf.Len() >= autoDictMinSampleBytes {
			samples = append(samples, buf.Bytes())
		}
	}

	if len(samples) < minSamples {
		return catalog.DictionaryRecord{}, fmt.Errorf("need at least %d samples for %q dictionary training (found %d)", minSamples, format, len(samples))
	}

	h := fnv.New32a()
	_, _ = io.WriteString(h, format)
	_, _ = fmt.Fprintf(h, "-%d", time.Now().UTC().UnixNano())
	dictID := h.Sum32()
	if dictID == 0 {
		dictID = 1001
	}

	dictBytes, err := zstdcodec.BuildDictionary(dictID, samples, "default")
	if err != nil {
		return catalog.DictionaryRecord{}, fmt.Errorf("build zstd dictionary: %w", err)
	}
	if len(dictBytes) == 0 {
		return catalog.DictionaryRecord{}, fmt.Errorf("built empty zstd dictionary")
	}

	version := fmt.Sprintf("auto-v%d", time.Now().UTC().Unix())
	return g.RegisterDictionary(ctx, format, version, dictBytes)
}

func isAutoDictTextFormat(format string) bool {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "json", "csv", "log", "xml", "txt":
		return true
	default:
		return false
	}
}

var _ = detector.CategoryText
