package objects_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

const maxFileSize = 16

var aliceHeaders = map[string]string{objects.RoleHeader: "authenticated", objects.UserIDHeader: "alice-id"}

type testServer struct {
	router   http.Handler
	metadata *memoryMetadata
	files    *memoryFiles
}

func newTestServer() testServer {
	service, metadata, files := newService()
	router := objects.NewHandler(service, maxFileSize, discarded).Routes()
	return testServer{router: router, metadata: metadata, files: files}
}

func (server testServer) send(t *testing.T, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), method, target, body)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	recorder := httptest.NewRecorder()
	server.router.ServeHTTP(recorder, request)
	return recorder
}

func (server testServer) upload(t *testing.T, target, content string) {
	t.Helper()
	headers := map[string]string{"Content-Type": "text/plain"}
	for name, value := range aliceHeaders {
		headers[name] = value
	}
	recorder := server.send(t, http.MethodPost, target, strings.NewReader(content), headers)
	require.Equal(t, http.StatusCreated, recorder.Code, recorder.Body.String())
}

func TestUploadAnswersWithTheStoredObject(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodPost, "/object/avatars/alice/me.txt", strings.NewReader("hello"),
		map[string]string{objects.RoleHeader: "authenticated", objects.UserIDHeader: "alice-id", "Content-Type": "text/plain; charset=utf-8"})

	assert.Equal(t, http.StatusCreated, recorder.Code)
	assert.JSONEq(t, `{"bucket":"avatars","name":"alice/me.txt","size":5,"content_type":"text/plain; charset=utf-8",
		"cache_control":"max-age=3600","user_metadata":{},
		"created_at":"2026-12-04T10:00:00Z","updated_at":"2026-12-04T10:00:00Z"}`, recorder.Body.String())
}

func TestUploadReplacesOnlyWhenAsked(t *testing.T) {
	tests := []struct {
		name           string
		upsert         string
		expectedStatus int
	}{
		{name: "without upsert", upsert: "", expectedStatus: http.StatusConflict},
		{name: "with upsert", upsert: "true", expectedStatus: http.StatusOK},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()
			server.upload(t, "/object/avatars/me.txt", "first")

			recorder := server.send(t, http.MethodPost, "/object/avatars/me.txt", strings.NewReader("second"),
				map[string]string{objects.RoleHeader: "authenticated", objects.UserIDHeader: "alice-id", objects.UpsertHeader: test.upsert})

			assert.Equal(t, test.expectedStatus, recorder.Code)
		})
	}
}

func TestUploadRefusesFilesOverTheLimit(t *testing.T) {
	tests := []struct {
		name string
		body io.Reader
	}{
		{name: "announced size", body: strings.NewReader(strings.Repeat("a", maxFileSize+1))},
		// io.MultiReader hides the length, as a chunked upload does.
		{name: "streamed", body: io.MultiReader(strings.NewReader(strings.Repeat("a", maxFileSize+1)))},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()

			recorder := server.send(t, http.MethodPost, "/object/avatars/big.bin", test.body, aliceHeaders)

			assert.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)
			assert.Contains(t, recorder.Body.String(), "file_too_large")
			assert.Empty(t, server.files.contents)
			assert.Zero(t, server.metadata.calls)
		})
	}
}

func TestDownloadServesTheContentsSafely(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/page.html", "<script>")

	recorder := server.send(t, http.MethodGet, "/object/avatars/page.html", nil, aliceHeaders)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "<script>", recorder.Body.String())
	assert.Equal(t, "text/plain", recorder.Header().Get("Content-Type"))
	assert.Equal(t, "nosniff", recorder.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "sandbox", recorder.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "private, no-cache", recorder.Header().Get("Cache-Control"))
}

func TestDownloadAnswersRangeRequests(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/me.txt", "0123456789")

	recorder := server.send(t, http.MethodGet, "/object/avatars/me.txt", nil,
		map[string]string{objects.RoleHeader: "authenticated", objects.UserIDHeader: "alice-id", "Range": "bytes=2-4"})

	assert.Equal(t, http.StatusPartialContent, recorder.Code)
	assert.Equal(t, "234", recorder.Body.String())
}

func TestPublicDownloadNeedsNoIdentityButAPublicBucket(t *testing.T) {
	tests := []struct {
		name           string
		bucket         string
		expectedStatus int
	}{
		{name: "public bucket", bucket: "logos", expectedStatus: http.StatusOK},
		{name: "private bucket", bucket: "avatars", expectedStatus: http.StatusNotFound},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()
			server.upload(t, "/object/"+test.bucket+"/logo.txt", "logo")

			recorder := server.send(t, http.MethodGet, "/public/"+test.bucket+"/logo.txt", nil, nil)

			assert.Equal(t, test.expectedStatus, recorder.Code)
		})
	}
}

func TestPublicDownloadsMayBeCached(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/logos/logo.txt", "logo")

	recorder := server.send(t, http.MethodGet, "/public/logos/logo.txt", nil, nil)

	assert.Equal(t, "max-age=3600", recorder.Header().Get("Cache-Control"))
}

func TestRequestsNeedAnIdentityFromTheGateway(t *testing.T) {
	tests := []struct {
		name    string
		headers map[string]string
	}{
		{name: "no role", headers: nil},
		{name: "database owner role", headers: map[string]string{objects.RoleHeader: "postgres"}},
		{name: "authenticated without user", headers: map[string]string{objects.RoleHeader: "authenticated"}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()

			recorder := server.send(t, http.MethodPost, "/object/avatars/me.txt", strings.NewReader("x"), test.headers)

			assert.Equal(t, http.StatusUnauthorized, recorder.Code)
			assert.Empty(t, server.files.contents)
		})
	}
}

func TestMapsRefusalsToHTTPStatuses(t *testing.T) {
	tests := []struct {
		name           string
		refusal        error
		expectedStatus int
		expectedError  string
	}{
		{name: "policy refuses", refusal: objects.ErrPermissionDenied, expectedStatus: http.StatusForbidden, expectedError: "permission_denied"},
		{name: "bucket not empty", refusal: objects.ErrBucketNotEmpty, expectedStatus: http.StatusConflict, expectedError: "bucket_not_empty"},
		{name: "bucket missing", refusal: objects.ErrBucketNotFound, expectedStatus: http.StatusNotFound, expectedError: "bucket_not_found"},
		{name: "unexpected failure", refusal: io.ErrUnexpectedEOF, expectedStatus: http.StatusInternalServerError, expectedError: "internal_error"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()
			server.metadata.refusal = test.refusal

			recorder := server.send(t, http.MethodDelete, "/bucket/avatars", nil, aliceHeaders)

			assert.Equal(t, test.expectedStatus, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"error":"`+test.expectedError+`"`)
		})
	}
}

func TestUnknownObjectsAnswerNotFound(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodGet, "/object/avatars/missing.txt", nil, aliceHeaders)

	assert.Equal(t, http.StatusNotFound, recorder.Code)
}

func TestTheCallersMetadataReachesTheDatabase(t *testing.T) {
	server := newTestServer()

	server.send(t, http.MethodGet, "/bucket", nil, map[string]string{
		objects.RoleHeader: "authenticated", objects.UserIDHeader: "alice-id",
		objects.UserMetadataHeader: `{"name":"Alice"}`, objects.AppMetadataHeader: `{"plan":"pro"}`,
	})

	assert.Equal(t, objects.Caller{
		Role: "authenticated", UserID: "alice-id", UserMetadata: `{"name":"Alice"}`, AppMetadata: `{"plan":"pro"}`,
	}, server.metadata.lastCaller)
}

func TestTheCallersClaimsReachTheDatabase(t *testing.T) {
	server := newTestServer()

	server.send(t, http.MethodGet, "/bucket", nil, map[string]string{
		objects.RoleHeader: "authenticated", objects.UserIDHeader: "alice-id", objects.ClaimsHeader: `{"aal":"aal2"}`,
	})

	assert.Equal(t, objects.Caller{Role: "authenticated", UserID: "alice-id", Claims: `{"aal":"aal2"}`}, server.metadata.lastCaller)
}

func TestCreateBucketReadsItsDescription(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodPost, "/bucket", strings.NewReader(`{"id":"photos","public":true}`),
		map[string]string{objects.RoleHeader: "service_role"})

	assert.Equal(t, http.StatusCreated, recorder.Code)
	assert.JSONEq(t, `{"id":"photos","public":true,"file_size_limit":null,"allowed_mime_types":null,
		"created_at":"2026-12-04T10:00:00Z","updated_at":"2026-12-04T10:00:00Z"}`, recorder.Body.String())
}

func TestCreateBucketRejectsUnknownFields(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodPost, "/bucket", strings.NewReader(`{"id":"photos","owner":"x"}`),
		map[string]string{objects.RoleHeader: "service_role"})

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestListsAnswerEmptyArraysRatherThanNull(t *testing.T) {
	tests := []struct {
		name   string
		target string
	}{
		{name: "buckets", target: "/bucket"},
		{name: "objects", target: "/list/avatars?prefix=alice/&limit=10"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()

			recorder := server.send(t, http.MethodGet, test.target, nil, aliceHeaders)

			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.JSONEq(t, `[]`, recorder.Body.String())
		})
	}
}

func TestListRejectsANonNumericLimit(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodGet, "/list/avatars?limit=all", nil, aliceHeaders)

	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}
