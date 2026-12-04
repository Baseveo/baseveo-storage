package objects_test

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

func TestUploadStoresContentsThenTheirDescription(t *testing.T) {
	service, metadata, files := newService()

	object, created, err := service.Upload(t.Context(), alice, "avatars", "alice/me.png", "image/png", strings.NewReader("png bytes"), false)

	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, objects.Object{
		Bucket: "avatars", Name: "alice/me.png", Size: 9, ContentType: "image/png",
		CreatedAt: uploadedAt, UpdatedAt: uploadedAt, FileID: "file-1",
	}, object)
	assert.Equal(t, []byte("png bytes"), files.contents["file-1"])
	assert.Equal(t, "file-1", metadata.objects["avatars/alice/me.png"].FileID)
}

func TestUploadDefaultsToBinaryContent(t *testing.T) {
	service, _, _ := newService()

	object, _, err := service.Upload(t.Context(), alice, "avatars", "notes", "", strings.NewReader("x"), false)

	require.NoError(t, err)
	assert.Equal(t, "application/octet-stream", object.ContentType)
}

func TestReplacingAnObjectRemovesTheOldContents(t *testing.T) {
	service, _, files := newService()
	_, _, err := service.Upload(t.Context(), alice, "avatars", "me.png", "image/png", strings.NewReader("old"), false)
	require.NoError(t, err)

	_, created, err := service.Upload(t.Context(), alice, "avatars", "me.png", "image/png", strings.NewReader("new"), true)

	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, []string{"file-1"}, files.removed)
	assert.Equal(t, []byte("new"), files.contents["file-2"])
}

func TestARefusedUploadLeavesNoContents(t *testing.T) {
	tests := []struct {
		name          string
		refusal       error
		bucket        string
		existing      bool
		refusedFileID string
		expectedError error
	}{
		{name: "policy refuses", refusal: objects.ErrPermissionDenied, bucket: "avatars", refusedFileID: "file-1", expectedError: objects.ErrPermissionDenied},
		{name: "unknown bucket", bucket: "missing", refusedFileID: "file-1", expectedError: objects.ErrBucketNotFound},
		{name: "existing object without replace", bucket: "avatars", existing: true, refusedFileID: "file-2", expectedError: objects.ErrAlreadyExists},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, metadata, files := newService()
			if test.existing {
				_, _, err := service.Upload(t.Context(), alice, test.bucket, "me.png", "", strings.NewReader("first"), false)
				require.NoError(t, err)
			}
			metadata.refusal = test.refusal

			_, _, err := service.Upload(t.Context(), alice, test.bucket, "me.png", "", strings.NewReader("second"), false)

			require.ErrorIs(t, err, test.expectedError)
			assert.NotContains(t, files.contents, test.refusedFileID)
			assert.Contains(t, files.removed, test.refusedFileID)
		})
	}
}

func TestUploadChecksTheLocationBeforeStoringAnything(t *testing.T) {
	tests := []struct {
		name   string
		bucket string
		object string
	}{
		{name: "uppercase bucket", bucket: "Avatars", object: "me.png"},
		{name: "parent segment", bucket: "avatars", object: "../auth/users"},
		{name: "empty segment", bucket: "avatars", object: "alice//me.png"},
		{name: "leading slash", bucket: "avatars", object: "/me.png"},
		{name: "control character", bucket: "avatars", object: "me\n.png"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, metadata, files := newService()

			_, _, err := service.Upload(t.Context(), alice, test.bucket, test.object, "", strings.NewReader("x"), false)

			require.ErrorIs(t, err, objects.ErrInvalidInput)
			assert.Empty(t, files.contents)
			assert.Zero(t, metadata.calls)
		})
	}
}

func TestUploadRejectsAMalformedContentType(t *testing.T) {
	service, _, files := newService()

	_, _, err := service.Upload(t.Context(), alice, "avatars", "me.png", "image/png; =broken", strings.NewReader("x"), false)

	require.ErrorIs(t, err, objects.ErrInvalidInput)
	assert.Empty(t, files.contents)
}

func TestAFailedWriteRecordsNothing(t *testing.T) {
	service, metadata, _ := newService()
	failing := io.MultiReader(strings.NewReader("part"), errorReader{errors.New("connection reset")})

	_, _, err := service.Upload(t.Context(), alice, "avatars", "me.png", "", failing, false)

	require.Error(t, err)
	assert.Zero(t, metadata.calls)
}

type errorReader struct{ err error }

func (reader errorReader) Read([]byte) (int, error) { return 0, reader.err }

func TestDownloadOpensTheContents(t *testing.T) {
	service, _, _ := newService()
	_, _, err := service.Upload(t.Context(), alice, "avatars", "me.png", "image/png", strings.NewReader("png bytes"), false)
	require.NoError(t, err)

	object, file, err := service.Download(t.Context(), alice, "avatars", "me.png")

	require.NoError(t, err)
	content, err := io.ReadAll(file)
	require.NoError(t, err)
	assert.Equal(t, "png bytes", string(content))
	assert.Equal(t, "image/png", object.ContentType)
}

func TestDownloadReportsContentsDeletedInTheMeantimeAsNotFound(t *testing.T) {
	service, _, files := newService()
	_, _, err := service.Upload(t.Context(), alice, "avatars", "me.png", "", strings.NewReader("x"), false)
	require.NoError(t, err)
	delete(files.contents, "file-1")

	_, _, err = service.Download(t.Context(), alice, "avatars", "me.png")

	require.ErrorIs(t, err, objects.ErrNotFound)
}

func TestDeleteRemovesTheContentsAfterTheDescription(t *testing.T) {
	service, metadata, files := newService()
	_, _, err := service.Upload(t.Context(), alice, "avatars", "me.png", "", strings.NewReader("x"), false)
	require.NoError(t, err)

	_, err = service.Delete(t.Context(), alice, "avatars", "me.png")

	require.NoError(t, err)
	assert.Empty(t, metadata.objects)
	assert.Equal(t, []string{"file-1"}, files.removed)
}

func TestARefusedDeleteKeepsTheContents(t *testing.T) {
	service, metadata, files := newService()
	_, _, err := service.Upload(t.Context(), alice, "avatars", "me.png", "", strings.NewReader("x"), false)
	require.NoError(t, err)
	metadata.refusal = objects.ErrPermissionDenied

	_, err = service.Delete(t.Context(), alice, "avatars", "me.png")

	require.ErrorIs(t, err, objects.ErrPermissionDenied)
	assert.Empty(t, files.removed)
}

func TestListChecksThePage(t *testing.T) {
	tests := []struct {
		name    string
		options objects.ListOptions
	}{
		{name: "zero limit", options: objects.ListOptions{Limit: 0}},
		{name: "limit over 1000", options: objects.ListOptions{Limit: 1001}},
		{name: "negative offset", options: objects.ListOptions{Limit: 10, Offset: -1}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, metadata, _ := newService()

			_, err := service.List(t.Context(), alice, "avatars", test.options)

			require.ErrorIs(t, err, objects.ErrInvalidInput)
			assert.Zero(t, metadata.calls)
		})
	}
}
