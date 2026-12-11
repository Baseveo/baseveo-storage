package objects

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"
)

const (
	// orphanAge is how long ago contents must have been written to count as orphans: an upload
	// writes its contents, then records its row, and must not lose its file in between.
	orphanAge = time.Hour
	// orphanBatchSize is how many file IDs one metadata query checks.
	orphanBatchSize = 1000
)

// RemoveOrphanFiles deletes the contents that no object points to, and the leftovers of
// interrupted uploads, when they were written more than an hour ago. A hard stop between
// writing a file and recording it, or a removal that failed, leaves such files on disk, where
// nobody can reach them. It returns how many files it deleted.
func (service *Service) RemoveOrphanFiles(ctx context.Context) (int, error) {
	before := service.now().Add(-orphanAge)
	removed, err := service.files.RemoveUnfinished(before)
	if err != nil {
		return removed, fmt.Errorf("remove unfinished uploads: %w", err)
	}
	fileIDs, err := service.files.FileIDs(before)
	if err != nil {
		return removed, fmt.Errorf("list contents: %w", err)
	}
	for batch := range slices.Chunk(fileIDs, orphanBatchSize) {
		unused, err := service.metadata.UnusedFileIDs(ctx, batch)
		if err != nil {
			return removed, fmt.Errorf("find orphan files: %w", err)
		}
		for _, fileID := range unused {
			if err := service.files.Remove(fileID); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return removed, fmt.Errorf("remove orphan file %s: %w", fileID, err)
			}
			removed++
		}
	}
	return removed, nil
}
