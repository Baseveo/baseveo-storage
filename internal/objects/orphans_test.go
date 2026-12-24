package objects_test

import (
	"context"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

func TestOrphanFilesAreRemovedAndRecordedOnesKept(t *testing.T) {
	fixture := newServiceFixture()
	uploadText(t, fixture.service, "avatars", "alice/me.txt", "kept")
	fixture.files.contents["orphan"] = []byte("lost")
	fixture.files.unfinished = 2

	report, err := fixture.service.RemoveOrphanFiles(t.Context())

	require.NoError(t, err)
	assert.Equal(t, objects.OrphanReport{Checked: 2, Removed: 3}, report, "the orphan and the two unfinished uploads")
	assert.Equal(t, []string{"orphan"}, fixture.files.removed)
	assert.Contains(t, fixture.files.contents, "file-1")
}

func TestOrphanFilesAreFoundBeyondOneBatch(t *testing.T) {
	fixture := newServiceFixture()
	addOrphans(fixture, 2500)

	report, err := fixture.service.RemoveOrphanFiles(t.Context())

	require.NoError(t, err)
	assert.Equal(t, objects.OrphanReport{Checked: 2500, Removed: 2500}, report)
	assert.Equal(t, 1000, fixture.files.largestBatch)
	assert.Empty(t, fixture.files.contents)
}

func addOrphans(fixture serviceFixture, count int) {
	for index := range count {
		fixture.files.contents["orphan-"+strconv.Itoa(index)] = []byte("lost")
	}
}

func TestAFailedQueryKeepsItsBatchAndTheNextSearchFinishes(t *testing.T) {
	fixture := newServiceFixture()
	uploadText(t, fixture.service, "avatars", "alice/me.txt", "kept")
	addOrphans(fixture, 2999)
	fixture.metadata.unusedFails = func(call int) bool { return call == 1 }

	first, firstErr := fixture.service.RemoveOrphanFiles(t.Context())
	left := len(fixture.files.contents)
	second, secondErr := fixture.service.RemoveOrphanFiles(t.Context())

	require.ErrorContains(t, firstErr, "database unavailable")
	assert.Equal(t, objects.OrphanReport{Checked: 2000, Removed: 2000, Skipped: 1000}, first)
	assert.Equal(t, 1000, left)
	require.NoError(t, secondErr)
	assert.Equal(t, objects.OrphanReport{Checked: 1000, Removed: 999}, second)
	assert.Contains(t, fixture.files.contents, "file-1")
}

func TestTheSearchGivesUpWhenTheDatabaseIsDown(t *testing.T) {
	fixture := newServiceFixture()
	addOrphans(fixture, 10_000)
	fixture.metadata.unusedFails = func(int) bool { return true }

	report, err := fixture.service.RemoveOrphanFiles(t.Context())

	require.ErrorContains(t, err, "3 batches failed in a row")
	assert.Equal(t, objects.OrphanReport{Skipped: 3000}, report)
	assert.Empty(t, fixture.files.removed)
}

func TestAFileThatCannotBeRemovedDoesNotKeepTheOthers(t *testing.T) {
	fixture := newServiceFixture()
	addOrphans(fixture, 5)
	fixture.files.stuck = map[string]bool{"orphan-1": true, "orphan-3": true}

	report, err := fixture.service.RemoveOrphanFiles(t.Context())

	require.ErrorContains(t, err, "remove orphan file orphan-1: permission denied")
	assert.Equal(t, objects.OrphanReport{Checked: 5, Removed: 3, Failed: 2}, report)
}

func TestTheSearchStopsBetweenTwoBatches(t *testing.T) {
	fixture := newServiceFixture()
	addOrphans(fixture, 3000)
	ctx, cancel := context.WithCancel(t.Context())
	fixture.metadata.unusedFails = func(int) bool {
		cancel()
		return false
	}

	interrupted, err := fixture.service.RemoveOrphanFiles(ctx)
	fixture.metadata.unusedFails = nil
	resumed, resumedErr := fixture.service.RemoveOrphanFiles(t.Context())

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, objects.OrphanReport{Checked: 1000, Removed: 1000}, interrupted)
	require.NoError(t, resumedErr)
	assert.Equal(t, objects.OrphanReport{Checked: 2000, Removed: 2000}, resumed)
}
