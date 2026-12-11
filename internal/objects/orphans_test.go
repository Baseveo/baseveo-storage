package objects_test

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrphanFilesAreRemovedAndRecordedOnesKept(t *testing.T) {
	fixture := newServiceFixture()
	uploadText(t, fixture.service, "avatars", "alice/me.txt", "kept")
	fixture.files.contents["orphan"] = []byte("lost")
	fixture.files.unfinished = 2

	removed, err := fixture.service.RemoveOrphanFiles(t.Context())

	require.NoError(t, err)
	assert.Equal(t, 3, removed, "the orphan and the two unfinished uploads")
	assert.Equal(t, []string{"orphan"}, fixture.files.removed)
	assert.Contains(t, fixture.files.contents, "file-1")
}

func TestOrphanFilesAreFoundBeyondOneBatch(t *testing.T) {
	fixture := newServiceFixture()
	for index := range 2500 {
		fixture.files.contents["orphan-"+strconv.Itoa(index)] = []byte("lost")
	}

	removed, err := fixture.service.RemoveOrphanFiles(t.Context())

	require.NoError(t, err)
	assert.Equal(t, 2500, removed)
	assert.Empty(t, fixture.files.contents)
}
