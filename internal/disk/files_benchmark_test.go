//go:build integration

package disk_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/disk"
)

// BenchmarkFileIDs goes through directories of growing sizes. peak-heap-KB, the most memory in use
// during a walk beyond what was in use before it, must stay flat.
func BenchmarkFileIDs(b *testing.B) {
	for _, count := range []int{10_000, 100_000} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			root := b.TempDir()
			files, err := disk.New(root)
			require.NoError(b, err)
			for range count {
				require.NoError(b, os.WriteFile(filepath.Join(root, disk.NewFileID()), nil, 0o600))
			}
			var start, current runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&start)
			peak := uint64(0)

			for b.Loop() {
				seen := 0
				err := files.FileIDs(b.Context(), time.Now().Add(time.Hour), 1000, func(batch []string) error {
					seen += len(batch)
					// Without what the collector could already take back.
					if seen%10_000 == 0 {
						runtime.GC()
						runtime.ReadMemStats(&current)
						peak = max(peak, current.HeapAlloc-min(current.HeapAlloc, start.HeapAlloc))
					}
					return nil
				})
				require.NoError(b, err)
				require.Equal(b, count, seen)
			}

			b.ReportMetric(float64(peak)/1024, "peak-heap-KB")
		})
	}
}
