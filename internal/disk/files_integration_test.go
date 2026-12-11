//go:build integration

package disk_test

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/disk"
)

func TestWriteThenOpenGivesBackTheContents(t *testing.T) {
	files, err := disk.New(t.TempDir())
	require.NoError(t, err)
	fileID := disk.NewFileID()

	size, err := files.Write(fileID, strings.NewReader("hello"))
	require.NoError(t, err)
	file, err := files.Open(fileID)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, file.Close()) })
	content, err := io.ReadAll(file)

	require.NoError(t, err)
	assert.Equal(t, int64(5), size)
	assert.Equal(t, "hello", string(content))
}

func TestAFailedWriteLeavesNoFile(t *testing.T) {
	root := t.TempDir()
	files, err := disk.New(root)
	require.NoError(t, err)
	cause := errors.New("client went away")

	_, err = files.Write(disk.NewFileID(), io.MultiReader(strings.NewReader("part"), failingReader{cause}))

	require.ErrorIs(t, err, cause)
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestRemoveDeletesTheContents(t *testing.T) {
	files, err := disk.New(t.TempDir())
	require.NoError(t, err)
	fileID := disk.NewFileID()
	_, err = files.Write(fileID, strings.NewReader("x"))
	require.NoError(t, err)

	require.NoError(t, files.Remove(fileID))
	_, err = files.Open(fileID)

	assert.ErrorIs(t, err, fs.ErrNotExist)
}

func TestIdentifiersThatAreNotGeneratedUUIDsAreRefused(t *testing.T) {
	files, err := disk.New(t.TempDir())
	require.NoError(t, err)

	_, err = files.Open("../../etc/passwd")

	assert.ErrorIs(t, err, disk.ErrInvalidFileID)
}

// writeOld writes a file under root and dates it two hours back.
func writeOld(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
	twoHoursAgo := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(path, twoHoursAgo, twoHoursAgo))
}

func TestFileIDsListsTheContentsWrittenBefore(t *testing.T) {
	root := t.TempDir()
	files, err := disk.New(root)
	require.NoError(t, err)
	old, recent := disk.NewFileID(), disk.NewFileID()
	writeOld(t, filepath.Join(root, old))
	writeOld(t, filepath.Join(root, "notes.txt"))
	_, err = files.Write(recent, strings.NewReader("x"))
	require.NoError(t, err)

	fileIDs, err := files.FileIDs(time.Now().Add(-time.Hour))

	require.NoError(t, err)
	assert.Equal(t, []string{old}, fileIDs)
}

func TestRemoveUnfinishedDeletesOnlyOldTemporaryFiles(t *testing.T) {
	root := t.TempDir()
	files, err := disk.New(root)
	require.NoError(t, err)
	old, recent, contents := filepath.Join(root, ".upload-old"), filepath.Join(root, ".upload-recent"), filepath.Join(root, disk.NewFileID())
	writeOld(t, old)
	writeOld(t, contents)
	require.NoError(t, os.WriteFile(recent, []byte("part"), 0o600))

	removed, err := files.RemoveUnfinished(time.Now().Add(-time.Hour))

	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	assert.NoFileExists(t, old)
	assert.FileExists(t, recent, "an upload may still be writing it")
	assert.FileExists(t, contents)
}

type failingReader struct{ err error }

func (reader failingReader) Read([]byte) (int, error) { return 0, reader.err }
