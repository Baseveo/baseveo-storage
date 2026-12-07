package objects_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

func TestASignedTokenVerifiesForItsObjectUntilItExpires(t *testing.T) {
	now := &clock{now: uploadedAt}
	signer := newSigner(now)
	token, expiresAt := signer.Sign("avatars", "alice/me.png", time.Minute)

	assert.Equal(t, uploadedAt.Add(time.Minute), expiresAt)
	require.NoError(t, signer.Verify("avatars", "alice/me.png", token))

	now.now = expiresAt
	var signatureError *objects.SignatureError
	require.ErrorAs(t, signer.Verify("avatars", "alice/me.png", token), &signatureError)
	assert.Equal(t, objects.ReasonTokenExpired, signatureError.Reason)
}

func TestASignedTokenIsRefusedForAnythingElse(t *testing.T) {
	now := &clock{now: uploadedAt}
	signer := newSigner(now)
	token, _ := signer.Sign("avatars", "alice/me.png", time.Minute)
	expiry, mac, _ := strings.Cut(token, ".")
	otherSigner, err := objects.NewURLSigner("another gateway secret of 32 bytes", now.Now)
	require.NoError(t, err)
	otherToken, _ := otherSigner.Sign("avatars", "alice/me.png", time.Minute)

	tests := []struct {
		name           string
		bucket         string
		object         string
		token          string
		expectedReason string
	}{
		{name: "no token", bucket: "avatars", object: "alice/me.png", token: "", expectedReason: objects.ReasonMissingToken},
		{name: "another object", bucket: "avatars", object: "bob/me.png", token: token, expectedReason: objects.ReasonInvalidToken},
		{name: "another bucket", bucket: "logos", object: "alice/me.png", token: token, expectedReason: objects.ReasonInvalidToken},
		{name: "extended expiry", bucket: "avatars", object: "alice/me.png", token: "9999999999." + mac, expectedReason: objects.ReasonInvalidToken},
		{name: "altered signature", bucket: "avatars", object: "alice/me.png", token: expiry + ".AAAA" + mac[4:], expectedReason: objects.ReasonInvalidToken},
		{name: "no separator", bucket: "avatars", object: "alice/me.png", token: expiry + mac, expectedReason: objects.ReasonInvalidToken},
		{name: "not base64", bucket: "avatars", object: "alice/me.png", token: expiry + ".***", expectedReason: objects.ReasonInvalidToken},
		{name: "another key", bucket: "avatars", object: "alice/me.png", token: otherToken, expectedReason: objects.ReasonInvalidToken},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := signer.Verify(test.bucket, test.object, test.token)

			var signatureError *objects.SignatureError
			require.ErrorAs(t, err, &signatureError)
			assert.Equal(t, test.expectedReason, signatureError.Reason)
			assert.ErrorIs(t, err, objects.ErrInvalidSignature)
		})
	}
}

func TestAForgedTokenIsNeverReportedAsExpired(t *testing.T) {
	now := &clock{now: uploadedAt}
	signer := newSigner(now)
	token, expiresAt := signer.Sign("avatars", "alice/me.png", time.Minute)
	now.now = expiresAt.Add(time.Hour)

	var signatureError *objects.SignatureError
	require.ErrorAs(t, signer.Verify("avatars", "bob/me.png", token), &signatureError)
	assert.Equal(t, objects.ReasonInvalidToken, signatureError.Reason)
}

func TestSigningNeedsTheRightToReadTheObject(t *testing.T) {
	tests := []struct {
		name          string
		refusal       error
		object        string
		expectedError error
	}{
		{name: "policy refuses", refusal: objects.ErrPermissionDenied, object: "alice/me.txt", expectedError: objects.ErrPermissionDenied},
		{name: "invisible or missing", object: "alice/missing.txt", expectedError: objects.ErrNotFound},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, metadata, _ := newService()
			_, _, err := service.Upload(t.Context(), alice, "avatars", "alice/me.txt", "text/plain", strings.NewReader("hi"), false)
			require.NoError(t, err)
			metadata.refusal = test.refusal

			_, err = service.Sign(t.Context(), alice, "avatars", test.object, 60)

			assert.ErrorIs(t, err, test.expectedError)
		})
	}
}

func TestSigningChecksTheLifetime(t *testing.T) {
	tests := []struct {
		name     string
		lifetime int
	}{
		{name: "zero", lifetime: 0},
		{name: "negative", lifetime: -1},
		{name: "over a week", lifetime: 7*24*60*60 + 1},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service, metadata, _ := newService()

			_, err := service.Sign(t.Context(), alice, "avatars", "alice/me.txt", test.lifetime)

			var inputError *objects.InputError
			require.ErrorAs(t, err, &inputError)
			assert.Equal(t, "expires_in", inputError.Parameter)
			assert.Zero(t, metadata.calls)
		})
	}
}

func TestASignedPathEscapesTheObjectName(t *testing.T) {
	service, _, _ := newService()
	_, _, err := service.Upload(t.Context(), alice, "avatars", "alice/100% sure?.txt", "text/plain", strings.NewReader("hi"), false)
	require.NoError(t, err)

	signed, err := service.Sign(t.Context(), alice, "avatars", "alice/100% sure?.txt", 60)

	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(signed.Path, "/signed/avatars/alice/100%25%20sure%3F.txt?token="), signed.Path)
}

func (server testServer) sign(t *testing.T, target, body string) string {
	t.Helper()
	recorder := server.send(t, http.MethodPost, target, strings.NewReader(body), aliceHeaders)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var signed struct {
		Path      string `json:"signed_path"`
		ExpiresAt string `json:"expires_at"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &signed))
	return signed.Path
}

func TestASignedURLServesAPrivateFileWithoutIdentity(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/alice/me.txt", "hello")

	recorder := server.send(t, http.MethodPost, "/sign/avatars/alice/me.txt", strings.NewReader(`{"expires_in":60}`), aliceHeaders)
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var signed map[string]string
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &signed))
	assert.Equal(t, "2026-12-04T10:01:00Z", signed["expires_at"])

	download := server.send(t, http.MethodGet, signed["signed_path"], nil, nil)

	assert.Equal(t, http.StatusOK, download.Code, download.Body.String())
	assert.Equal(t, "hello", download.Body.String())
	assert.Equal(t, "sandbox", download.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "nosniff", download.Header().Get("X-Content-Type-Options"))
	assert.Equal(t, "private, no-cache", download.Header().Get("Cache-Control"))
	assert.Equal(t, "no-referrer", download.Header().Get("Referrer-Policy"))
}

func TestASignedURLAnswersRangeRequests(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/alice/me.txt", "0123456789")
	path := server.sign(t, "/sign/avatars/alice/me.txt", `{"expires_in":60}`)

	recorder := server.send(t, http.MethodGet, path, nil, map[string]string{"Range": "bytes=2-4"})

	assert.Equal(t, http.StatusPartialContent, recorder.Code)
	assert.Equal(t, "234", recorder.Body.String())
}

func TestSignedDownloadsRefuseBadTokens(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/alice/me.txt", "hello")
	server.upload(t, "/object/avatars/alice/secret.txt", "secret")
	path := server.sign(t, "/sign/avatars/alice/me.txt", `{"expires_in":60}`)
	_, query, _ := strings.Cut(path, "?")

	tests := []struct {
		name           string
		target         string
		advance        time.Duration
		expectedStatus int
		expectedError  string
		expectedReason string
	}{
		{name: "no token", target: "/signed/avatars/alice/me.txt", expectedStatus: http.StatusBadRequest, expectedError: "invalid_input", expectedReason: "missing_token"},
		{name: "token of another file", target: "/signed/avatars/alice/secret.txt?" + query, expectedStatus: http.StatusForbidden, expectedError: "invalid_signature", expectedReason: "invalid_token"},
		{name: "expired", target: path, advance: time.Minute, expectedStatus: http.StatusForbidden, expectedError: "invalid_signature", expectedReason: "token_expired"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server.clock.now = uploadedAt.Add(test.advance)

			recorder := server.send(t, http.MethodGet, test.target, nil, nil)

			assert.Equal(t, test.expectedStatus, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"error":"`+test.expectedError+`"`)
			assert.Contains(t, recorder.Body.String(), `"reason":"`+test.expectedReason+`"`)
			assert.Contains(t, recorder.Body.String(), `"parameter":"token"`)
			assert.NotContains(t, recorder.Body.String(), "secret")
		})
	}
}

func TestASignedURLStopsWorkingOnceTheFileIsDeleted(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/alice/me.txt", "hello")
	path := server.sign(t, "/sign/avatars/alice/me.txt", `{"expires_in":60}`)
	server.send(t, http.MethodDelete, "/object/avatars/alice/me.txt", nil, aliceHeaders)

	recorder := server.send(t, http.MethodGet, path, nil, nil)

	assert.Equal(t, http.StatusNotFound, recorder.Code)
}

func TestSigningNeedsAnIdentityAndAValidBody(t *testing.T) {
	tests := []struct {
		name           string
		headers        map[string]string
		body           string
		expectedStatus int
	}{
		{name: "no identity", headers: nil, body: `{"expires_in":60}`, expectedStatus: http.StatusUnauthorized},
		{name: "unknown field", headers: aliceHeaders, body: `{"expires_in":60,"download":true}`, expectedStatus: http.StatusBadRequest},
		{name: "missing lifetime", headers: aliceHeaders, body: `{}`, expectedStatus: http.StatusBadRequest},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()
			server.upload(t, "/object/avatars/alice/me.txt", "hello")

			recorder := server.send(t, http.MethodPost, "/sign/avatars/alice/me.txt", strings.NewReader(test.body), test.headers)

			assert.Equal(t, test.expectedStatus, recorder.Code, recorder.Body.String())
		})
	}
}
