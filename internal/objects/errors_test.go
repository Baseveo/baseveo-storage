package objects_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

// detailedError is the error format every service shares.
type detailedError struct {
	Error      string   `json:"error"`
	Reason     string   `json:"reason"`
	Message    string   `json:"message"`
	Code       string   `json:"code"`
	Hint       string   `json:"hint"`
	Table      string   `json:"table"`
	Constraint string   `json:"constraint"`
	Parameter  string   `json:"parameter"`
	Position   int      `json:"position"`
	Expected   []string `json:"expected"`
}

func decodeError(t *testing.T, recorder *httptest.ResponseRecorder) detailedError {
	t.Helper()
	assert.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
	assert.Equal(t, "nosniff", recorder.Header().Get("X-Content-Type-Options"))
	var body detailedError
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body), recorder.Body.String())
	return body
}

var serviceHeaders = map[string]string{objects.RoleHeader: "service_role"}

func TestInvalidNamesSayWhichPartOfTheRequestIsWrong(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		target   string
		body     string
		headers  map[string]string
		expected detailedError
	}{
		{
			name: "bucket in the path", method: http.MethodGet, target: "/list/Avatars", headers: aliceHeaders,
			expected: detailedError{
				Error: "invalid_input", Reason: "invalid_bucket_id", Parameter: "bucket",
				Message: `bucket ID "Avatars": a bucket ID has 1 to 63 lowercase letters, digits, - or _, and starts with a letter or digit`,
			},
		},
		{
			name: "bucket in the body", method: http.MethodPost, target: "/bucket", body: `{"id":"My Photos"}`, headers: serviceHeaders,
			expected: detailedError{
				Error: "invalid_input", Reason: "invalid_bucket_id", Parameter: "id",
				Message: `bucket ID "My Photos": a bucket ID has 1 to 63 lowercase letters, digits, - or _, and starts with a letter or digit`,
			},
		},
		{
			name: "object name", method: http.MethodGet, target: "/object/avatars/me%01.png", headers: aliceHeaders,
			expected: detailedError{
				Error: "invalid_input", Reason: "invalid_object_name", Parameter: "name",
				Message: "an object name must not contain control characters",
			},
		},
		{
			name: "content type", method: http.MethodPost, target: "/object/avatars/me.png", body: "x",
			headers: map[string]string{objects.RoleHeader: "service_role", "Content-Type": "image/"},
			expected: detailedError{
				Error: "invalid_input", Reason: "invalid_content_type", Parameter: "Content-Type",
				Message: `content type "image/" is not a media type such as image/png`,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()

			recorder := server.send(t, test.method, test.target, strings.NewReader(test.body), test.headers)

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Equal(t, test.expected, decodeError(t, recorder))
		})
	}
}

func TestListPagingErrorsNameTheParameter(t *testing.T) {
	tests := []struct {
		name     string
		query    string
		expected detailedError
	}{
		{
			name: "limit not a number", query: "limit=all",
			expected: detailedError{Error: "invalid_input", Reason: "invalid_integer", Parameter: "limit", Message: `limit "all" is not an integer`},
		},
		{
			name: "limit too high", query: "limit=5000",
			expected: detailedError{Error: "invalid_input", Reason: "out_of_range", Parameter: "limit", Message: "limit must be between 1 and 1000"},
		},
		{
			name: "negative offset", query: "offset=-1",
			expected: detailedError{Error: "invalid_input", Reason: "out_of_range", Parameter: "offset", Message: "offset must not be negative"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()

			recorder := server.send(t, http.MethodGet, "/list/avatars?"+test.query, nil, aliceHeaders)

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Equal(t, test.expected, decodeError(t, recorder))
		})
	}
}

func TestBucketBodyErrorsPointAtTheMistake(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		expected detailedError
	}{
		{
			name: "broken JSON", body: `{"id": photos}`,
			expected: detailedError{Error: "invalid_input", Reason: "invalid_json", Parameter: "body", Position: 8, Message: "request body must be a JSON object"},
		},
		{
			name: "unknown field", body: `{"id":"photos","owner":"x"}`,
			expected: detailedError{
				Error: "invalid_input", Reason: "unknown_field", Parameter: "owner", Message: `unknown field "owner"`, Expected: []string{"id", "public", "file_size_limit", "allowed_mime_types"},
			},
		},
		{
			name: "wrong type", body: `{"id":"photos","public":"yes"}`,
			expected: detailedError{Error: "invalid_input", Reason: "invalid_field_type", Parameter: "public", Message: `field "public" must be true or false`},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()

			recorder := server.send(t, http.MethodPost, "/bucket", strings.NewReader(test.body), serviceHeaders)

			assert.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Equal(t, test.expected, decodeError(t, recorder))
		})
	}
}

func TestBucketBodiesOverTheLimitAreNamed(t *testing.T) {
	server := newTestServer()
	body := `{"id":"` + strings.Repeat("a", 1<<20) + `"}`

	recorder := server.send(t, http.MethodPost, "/bucket", strings.NewReader(body), serviceHeaders)

	assert.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)
	assert.Equal(t, detailedError{
		Error: "invalid_input", Reason: "body_too_large", Parameter: "body", Message: "request body must not exceed 1 MiB",
	}, decodeError(t, recorder))
}

func TestMissingThingsAreNamed(t *testing.T) {
	tests := []struct {
		name     string
		refusal  error
		method   string
		target   string
		expected detailedError
	}{
		{
			name: "object", refusal: objects.ErrNotFound, method: http.MethodGet, target: "/object/avatars/alice/me.png",
			expected: detailedError{Error: "not_found", Message: `object "alice/me.png" not found in bucket "avatars"`},
		},
		{
			name: "bucket", refusal: objects.ErrBucketNotFound, method: http.MethodPost, target: "/object/avatars/me.png",
			expected: detailedError{Error: "bucket_not_found", Message: `bucket "avatars" not found`, Parameter: "bucket"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()
			server.metadata.refusal = test.refusal

			recorder := server.send(t, test.method, test.target, strings.NewReader("x"), serviceHeaders)

			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.Equal(t, test.expected, decodeError(t, recorder))
		})
	}
}

func TestConflictsSayHowToResolveThem(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		target   string
		body     string
		expected detailedError
	}{
		{
			name: "bucket exists", method: http.MethodPost, target: "/bucket", body: `{"id":"avatars"}`,
			expected: detailedError{Error: "already_exists", Reason: "bucket_exists", Message: `bucket "avatars" already exists`, Parameter: "id"},
		},
		{
			name: "object exists", method: http.MethodPost, target: "/object/avatars/me.png", body: "x",
			expected: detailedError{
				Error: "already_exists", Reason: "object_exists", Parameter: objects.UpsertHeader, Expected: []string{"true"},
				Message: `object "me.png" already exists in bucket "avatars": send X-Upsert: true to replace it`,
			},
		},
		{
			name: "bucket not empty", method: http.MethodDelete, target: "/bucket/avatars",
			expected: detailedError{Error: "bucket_not_empty", Message: `bucket "avatars" still has objects: empty it first`},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()
			server.metadata.refusal = objects.ErrAlreadyExists
			if test.method == http.MethodDelete {
				server.metadata.refusal = objects.ErrBucketNotEmpty
			}

			recorder := server.send(t, test.method, test.target, strings.NewReader(test.body), serviceHeaders)

			assert.Equal(t, http.StatusConflict, recorder.Code)
			assert.Equal(t, test.expected, decodeError(t, recorder))
		})
	}
}

func TestPostgresRefusalsKeepTheirDiagnostics(t *testing.T) {
	tests := []struct {
		name           string
		refusal        error
		expectedStatus int
		expected       detailedError
	}{
		{
			name: "policy",
			refusal: &objects.DatabaseError{
				Kind: objects.ErrPermissionDenied, Code: "42501", Message: `new row violates row-level security policy for table "objects"`,
			},
			expectedStatus: http.StatusForbidden,
			expected: detailedError{
				Error: "permission_denied", Reason: "insufficient_privilege", Code: "42501",
				Message: `new row violates row-level security policy for table "objects"`,
			},
		},
		{
			name: "check constraint",
			refusal: &objects.DatabaseError{
				Kind: objects.ErrInvalidInput, Code: "23514", Message: `new row for relation "objects" violates check constraint "objects_small"`,
				Hint: "keep it small", Table: "objects", Constraint: "objects_small",
			},
			expectedStatus: http.StatusBadRequest,
			expected: detailedError{
				Error: "invalid_input", Reason: "check_violation", Code: "23514", Hint: "keep it small", Table: "objects", Constraint: "objects_small",
				Message: `new row for relation "objects" violates check constraint "objects_small"`,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()
			server.metadata.refusal = test.refusal

			recorder := server.send(t, http.MethodPost, "/object/avatars/me.png", strings.NewReader("x"), aliceHeaders)

			assert.Equal(t, test.expectedStatus, recorder.Code)
			assert.Equal(t, test.expected, decodeError(t, recorder))
		})
	}
}

func TestFilesOverTheLimitGiveTheLimit(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodPost, "/object/avatars/me.png", strings.NewReader(strings.Repeat("x", maxFileSize+1)), aliceHeaders)

	assert.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)
	assert.Equal(t, detailedError{
		Error: "file_too_large", Message: fmt.Sprintf("the file is larger than %d bytes", maxFileSize),
	}, decodeError(t, recorder))
}

func TestUnknownRoutesAnswerInJSON(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodGet, "/nope", nil, aliceHeaders)

	assert.Equal(t, http.StatusNotFound, recorder.Code)
	assert.Equal(t, detailedError{Error: "not_found", Reason: "unknown_route", Message: "no route GET /nope"}, decodeError(t, recorder))
}

func TestUnacceptedMethodsListTheAcceptedOnes(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodPut, "/bucket", nil, aliceHeaders)

	assert.Equal(t, http.StatusMethodNotAllowed, recorder.Code)
	assert.Equal(t, "GET, HEAD, POST", recorder.Header().Get("Allow"))
	assert.Equal(t, detailedError{
		Error: "method_not_allowed", Message: "PUT is not accepted on /bucket", Expected: []string{"GET", "HEAD", "POST"},
	}, decodeError(t, recorder))
}
