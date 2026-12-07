package objects_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

func decodeBody[T any](t *testing.T, body string) T {
	t.Helper()
	var value T
	require.NoError(t, json.Unmarshal([]byte(body), &value), body)
	return value
}

func TestDownloadsCarryAnETagAndAnswerConditionalRequests(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/me.txt", "hello")

	first := server.send(t, http.MethodGet, "/object/avatars/me.txt", nil, aliceHeaders)
	headers := map[string]string{"If-None-Match": first.Header().Get("ETag")}
	for name, value := range aliceHeaders {
		headers[name] = value
	}
	again := server.send(t, http.MethodGet, "/object/avatars/me.txt", nil, headers)

	assert.Equal(t, `"file-1"`, first.Header().Get("ETag"))
	assert.Equal(t, http.StatusNotModified, again.Code)
}

func TestAHeadRequestGivesTheHeadersWithoutTheContents(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/me.txt", "hello")

	recorder := server.send(t, http.MethodHead, "/object/avatars/me.txt", nil, aliceHeaders)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "5", recorder.Header().Get("Content-Length"))
	assert.Empty(t, recorder.Body.String())
}

func TestTheDownloadParameterAsksTheBrowserToSaveTheFile(t *testing.T) {
	tests := []struct {
		query    string
		expected string
	}{
		{query: "?download", expected: `attachment; filename=me.txt`},
		{query: "?download=notes%20for%20bob.txt", expected: `attachment; filename="notes for bob.txt"`},
	}
	for _, test := range tests {
		t.Run(test.query, func(t *testing.T) {
			server := newTestServer()
			server.upload(t, "/object/avatars/alice/me.txt", "hello")

			recorder := server.send(t, http.MethodGet, "/object/avatars/alice/me.txt"+test.query, nil, aliceHeaders)

			assert.Equal(t, test.expected, recorder.Header().Get("Content-Disposition"))
		})
	}
}

func TestUploadHeadersDescribeTheFile(t *testing.T) {
	server := newTestServer()

	uploaded := server.send(t, http.MethodPost, "/object/logos/me.txt", strings.NewReader("x"), map[string]string{
		objects.RoleHeader: "service_role", objects.MetadataHeader: `{ "alt": "Me" }`, "Cache-Control": "public, max-age=60",
	})
	public := server.send(t, http.MethodGet, "/public/logos/me.txt", nil, nil)

	require.Equal(t, http.StatusCreated, uploaded.Code, uploaded.Body.String())
	assert.Contains(t, uploaded.Body.String(), `"user_metadata":{"alt":"Me"}`)
	assert.Equal(t, "public, max-age=60", public.Header().Get("Cache-Control"))
}

func TestUploadMetadataMustBeASmallJSONObject(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		expected string
	}{
		{name: "array", value: `["me"]`, expected: "invalid_metadata"},
		{name: "not JSON", value: `{alt}`, expected: "invalid_metadata"},
		{name: "too large", value: `{"alt":"` + strings.Repeat("a", 4096) + `"}`, expected: "metadata_too_large"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()

			recorder := server.send(t, http.MethodPost, "/object/avatars/me.txt", strings.NewReader("x"), map[string]string{
				objects.RoleHeader: "service_role", objects.MetadataHeader: test.value,
			})

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Equal(t, test.expected, decodeError(t, recorder).Reason)
			assert.Equal(t, objects.MetadataHeader, decodeError(t, recorder).Parameter)
		})
	}
}

func TestSignedRoutesNeedNoIdentity(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/me.txt", "hello")
	signed := server.send(t, http.MethodPost, "/sign/avatars/me.txt", strings.NewReader(`{"expires_in":60}`), aliceHeaders)
	require.Equal(t, http.StatusOK, signed.Code, signed.Body.String())
	upload := server.send(t, http.MethodPost, "/upload/sign/avatars/you.txt", nil, aliceHeaders)
	require.Equal(t, http.StatusOK, upload.Code, upload.Body.String())

	download := server.send(t, http.MethodGet, decodeBody[map[string]string](t, signed.Body.String())["signed_url"], nil, nil)
	uploaded := server.send(t, http.MethodPut, decodeBody[map[string]string](t, upload.Body.String())["signed_url"], strings.NewReader("hi"), nil)

	assert.Equal(t, "hello", download.Body.String())
	assert.Equal(t, "private, no-cache", download.Header().Get("Cache-Control"))
	assert.Equal(t, http.StatusCreated, uploaded.Code, uploaded.Body.String())
	assert.Equal(t, alice, server.metadata.lastPutCaller)
}

func TestABadSignatureIsNamed(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodGet, "/sign/avatars/me.txt?token=forged", nil, nil)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, detailedError{
		Error: "invalid_signature", Parameter: "token", Message: "the token is invalid, expired, already used or made for another file",
	}, decodeError(t, recorder))
}

func TestABucketLimitIsRemovedWithNull(t *testing.T) {
	server := newTestServer()
	server.metadata.buckets["avatars"] = objects.Bucket{ID: "avatars", FileSizeLimit: pointerTo[int64](4), AllowedMimeTypes: []string{"image/*"}}

	recorder := server.send(t, http.MethodPut, "/bucket/avatars", strings.NewReader(`{"file_size_limit":null}`), serviceHeaders)

	assert.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	assert.Contains(t, recorder.Body.String(), `"file_size_limit":null,"allowed_mime_types":["image/*"]`)
}

func TestABucketLimitOfTheWrongTypeIsNamed(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodPut, "/bucket/avatars", strings.NewReader(`{"allowed_mime_types":"image/png"}`), serviceHeaders)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Equal(t, detailedError{
		Error: "invalid_input", Reason: "invalid_field_type", Parameter: "allowed_mime_types",
		Message: `field "allowed_mime_types" must be an array of strings or null`,
	}, decodeError(t, recorder))
}

func TestAFileTooLargeForItsBucketGivesTheBucketsLimit(t *testing.T) {
	server := newTestServer()
	server.metadata.buckets["avatars"] = objects.Bucket{ID: "avatars", FileSizeLimit: pointerTo[int64](4)}

	recorder := server.send(t, http.MethodPost, "/object/avatars/me.txt", strings.NewReader("12345"), serviceHeaders)

	assert.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)
	assert.Equal(t, "the file is larger than 4 bytes", decodeError(t, recorder).Message)
}

func TestMovingOntoAnExistingFileSaysWhichOne(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/a.txt", "a")
	server.upload(t, "/object/avatars/b.txt", "b")

	recorder := server.send(t, http.MethodPost, "/move", strings.NewReader(`{"bucket":"avatars","from":"a.txt","to":"b.txt"}`), aliceHeaders)

	assert.Equal(t, http.StatusConflict, recorder.Code)
	assert.Equal(t, detailedError{
		Error: "already_exists", Reason: "object_exists", Parameter: "to", Message: `object "b.txt" already exists in bucket "avatars"`,
	}, decodeError(t, recorder))
}

func TestCopyingAMissingFileNamesTheSource(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodPost, "/copy", strings.NewReader(`{"bucket":"avatars","from":"a.txt","to":"b.txt"}`), aliceHeaders)

	assert.Equal(t, http.StatusNotFound, recorder.Code)
	assert.Equal(t, "from", decodeError(t, recorder).Parameter)
}

func TestInfoDescribesAFileWithoutItsContents(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/me.txt", "hello")

	recorder := server.send(t, http.MethodGet, "/info/avatars/me.txt", nil, aliceHeaders)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
	assert.Contains(t, recorder.Body.String(), `"size":5`)
}

func TestSeveralFilesAreDeletedAtOnce(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/a.txt", "a")

	recorder := server.send(t, http.MethodDelete, "/object/avatars", strings.NewReader(`{"names":["a.txt","b.txt"]}`), aliceHeaders)

	assert.Equal(t, http.StatusOK, recorder.Code)
	deleted := decodeBody[[]map[string]any](t, recorder.Body.String())
	require.Len(t, deleted, 1)
	assert.Equal(t, "a.txt", deleted[0]["name"])
}

func TestEmptyingABucketCountsWhatWasDeleted(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/a.txt", "a")

	recorder := server.send(t, http.MethodPost, "/bucket/avatars/empty", nil, serviceHeaders)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"deleted":1}`, recorder.Body.String())
}
