//go:build integration

package disk_test

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"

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

type failingReader struct{ err error }

func (reader failingReader) Read([]byte) (int, error) { return 0, reader.err }
