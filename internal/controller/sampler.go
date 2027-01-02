package controller

import (
	"bytes"
	"context"
	"fmt"
	"iris/internal/compression/registry"
	zstdcodec "iris/internal/compression/zstd"
	"iris/internal/storage"
)

const (
	defaultSampleWindowBytes int64 = 8 * 1024 // 8 KiB per region
	maxSampleRegions         int   = 5        // 5 distributed interior/edge windows (40 KiB max sample)
)

// SampleResult summarizes fast compressibility probing over bounded regions of an object.
type SampleResult struct {
	SampledBytes        int64   `json:"sampled_bytes"`
	CompressedBytes     int64   `json:"compressed_bytes"`
	SampleRatio         float64 `json:"sample_ratio"`
	EstimatedSavingsPct float64 `json:"estimated_savings_pct"`
	Regions             int     `json:"regions"`
}

// SampleObject reads bounded multi-region samples from physicalKey without exceeding file boundaries,
// compresses them with fast Zstandard, and returns estimated compressibility.
func SampleObject(ctx context.Context, store storage.ObjectStore, physicalKey string, totalSize int64) (SampleResult, error) {
	if totalSize <= 0 {
		return SampleResult{SampleRatio: 1.0, EstimatedSavingsPct: 0}, nil
	}

	var sampleBuf bytes.Buffer
	regions := 0

	// Small files: read exact file bytes up to totalSize (never beyond file boundaries).
	if totalSize <= defaultSampleWindowBytes*int64(maxSampleRegions) {
		chunk, err := store.GetRange(ctx, physicalKey, 0, totalSize)
		if err != nil {
			return SampleResult{}, fmt.Errorf("sample small object: %w", err)
		}
		sampleBuf.Write(chunk)
		regions = 1
	} else {
		maxStart := totalSize - defaultSampleWindowBytes
		pcts := []int64{5, 25, 50, 75, 92}
		offsets := make([]int64, 0, len(pcts))
		for _, p := range pcts {
			off := (totalSize * p) / 100
			if off > maxStart {
				off = maxStart
			}
			if off < 0 {
				off = 0
			}
			offsets = append(offsets, off)
		}
		for _, off := range offsets {
			if off < 0 {
				off = 0
			}
			length := defaultSampleWindowBytes
			if off+length > totalSize {
				length = totalSize - off
			}
			if length <= 0 {
				continue
			}
			chunk, err := store.GetRange(ctx, physicalKey, off, length)
			if err != nil {
				return SampleResult{}, fmt.Errorf("sample region offset=%d: %w", off, err)
			}
			sampleBuf.Write(chunk)
			regions++
		}
	}

	rawLen := int64(sampleBuf.Len())
	if rawLen == 0 {
		return SampleResult{SampleRatio: 1.0}, nil
	}

	var compBuf bytes.Buffer
	codec := zstdcodec.New()
	if _, err := codec.Compress(ctx, &sampleBuf, &compBuf, registry.CompressOptions{Level: "fast"}); err != nil {
		return SampleResult{}, fmt.Errorf("sample zstd probe: %w", err)
	}

	compLen := int64(compBuf.Len())
	ratio := float64(compLen) / float64(rawLen)
	savingsPct := (1.0 - ratio) * 100.0

	return SampleResult{
		SampledBytes:        rawLen,
		CompressedBytes:     compLen,
		SampleRatio:         ratio,
		EstimatedSavingsPct: savingsPct,
		Regions:             regions,
	}, nil
}

