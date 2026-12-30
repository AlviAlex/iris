package fuzz_test

import (
	videngine "iris/internal/engines/video"
	"testing"
)

func FuzzVideoV1Parsers(f *testing.F) {
	f.Add([]byte{0, 0, 0, 12, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 8, 'f', 'r', 'e', 'e'})
	f.Add([]byte{'R', 'I', 'F', 'F', 12, 0, 0, 0, 'A', 'V', 'I', ' ', 'J', 'U', 'N', 'K', 4, 0, 0, 0, 0, 0, 0, 0})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 2<<20 {
			return
		}
		if spans, err := videngine.ParseISOBMFFTopLevel(data); err == nil {
			var regs []videngine.PartitionRegion
			var storedOff int64
			for i, sp := range spans {
				regs = append(regs, videngine.PartitionRegion{
					RegionOrder:    i,
					RegionClass:    sp.Class,
					OriginalOffset: sp.Offset,
					OriginalLength: sp.Length,
					StoredOffset:   storedOff,
					StoredLength:   sp.Length,
					CodecID:        "none",
				})
				storedOff += sp.Length
			}
			if verr := videngine.ValidatePartition(int64(len(data)), regs); verr != nil {
				t.Fatalf("ParseISOBMFFTopLevel broke partition invariant: %v", verr)
			}
		}

		if spans, err := videngine.ParseAVITopLevel(data); err == nil {
			var regs []videngine.PartitionRegion
			var storedOff int64
			for i, sp := range spans {
				regs = append(regs, videngine.PartitionRegion{
					RegionOrder:    i,
					RegionClass:    sp.Class,
					OriginalOffset: sp.Offset,
					OriginalLength: sp.Length,
					StoredOffset:   storedOff,
					StoredLength:   sp.Length,
					CodecID:        "none",
				})
				storedOff += sp.Length
			}
			if verr := videngine.ValidatePartition(int64(len(data)), regs); verr != nil {
				t.Fatalf("ParseAVITopLevel broke partition invariant: %v", verr)
			}
		}
	})
}

