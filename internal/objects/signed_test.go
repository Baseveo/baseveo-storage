package objects_test

import (
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

var aliceAvatar = objects.Location{Bucket: "avatars", Name: "alice/me.png"}

// tokenOf reads the token query parameter of a signed URL.
func tokenOf(t *testing.T, signedURL string) string {
	t.Helper()
	parsed, err := url.Parse(signedURL)
	require.NoError(t, err)
	return parsed.Query().Get("token")
}

func TestASignedURLServesTheFileToAnyone(t *testing.T) {
	fixture := newServiceFixture()
	uploadText(t, fixture.service, "avatars", "alice/me.png", "png bytes")

	signedURL, err := fixture.service.SignURL(t.Context(), alice, aliceAvatar, time.Hour)
	require.NoError(t, err)
	object, file, err := fixture.service.DownloadSigned(t.Context(), aliceAvatar, tokenOf(t, signedURL))

	require.NoError(t, err)
	contents, err := io.ReadAll(file)
	require.NoError(t, err)
	assert.Equal(t, "png bytes", string(contents))
	assert.Equal(t, "alice/me.png", object.Name)
	assert.True(t, strings.HasPrefix(signedURL, "/sign/avatars/alice/me.png?token="), signedURL)
}

func TestASignedURLEscapesEachSegmentOfTheName(t *testing.T) {
	fixture := newServiceFixture()
	uploadText(t, fixture.service, "avatars", "alice/my photo?.png", "x")

	signedURL, err := fixture.service.SignURL(t.Context(), alice, objects.Location{Bucket: "avatars", Name: "alice/my photo?.png"}, time.Hour)

	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(signedURL, "/sign/avatars/alice/my%20photo%3F.png?token="), signedURL)
}

func TestASignedURLNeedsTheCallerToSeeTheFile(t *testing.T) {
	fixture := newServiceFixture()
	uploadText(t, fixture.service, "avatars", "alice/me.png", "x")
	fixture.metadata.refusal = objects.ErrNotFound

	_, err := fixture.service.SignURL(t.Context(), alice, aliceAvatar, time.Hour)

	require.ErrorIs(t, err, objects.ErrNotFound)
}

func TestASignedURLStopsWorking(t *testing.T) {
	tests := []struct {
		name     string
		change   func(t *testing.T, fixture serviceFixture)
		location objects.Location
		expected error
	}{
		{name: "after it expires", change: func(_ *testing.T, fixture serviceFixture) { fixture.clock.Advance(time.Hour) }, location: aliceAvatar, expected: objects.ErrInvalidSignature},
		{name: "once the file is replaced", change: func(t *testing.T, fixture serviceFixture) {
			_, _, err := fixture.service.Upload(t.Context(), alice, objects.UploadRequest{Location: aliceAvatar, Content: strings.NewReader("new"), Replace: true})
			require.NoError(t, err)
		}, location: aliceAvatar, expected: objects.ErrNotFound},
		{name: "once the file is deleted", change: func(t *testing.T, fixture serviceFixture) {
			_, err := fixture.service.Delete(t.Context(), alice, aliceAvatar)
			require.NoError(t, err)
		}, location: aliceAvatar, expected: objects.ErrNotFound},
		{name: "for another file", change: func(*testing.T, serviceFixture) {}, location: objects.Location{Bucket: "avatars", Name: "bob/me.png"}, expected: objects.ErrInvalidSignature},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newServiceFixture()
			uploadText(t, fixture.service, "avatars", "alice/me.png", "x")
			uploadText(t, fixture.service, "avatars", "bob/me.png", "x")
			signedURL, err := fixture.service.SignURL(t.Context(), alice, aliceAvatar, time.Hour)
			require.NoError(t, err)
			test.change(t, fixture)

			_, _, err = fixture.service.DownloadSigned(t.Context(), test.location, tokenOf(t, signedURL))

			require.ErrorIs(t, err, test.expected)
		})
	}
}

func TestAForgedSignatureIsRefused(t *testing.T) {
	fixture := newServiceFixture()
	uploadText(t, fixture.service, "avatars", "alice/me.png", "x")
	signedURL, err := fixture.service.SignURL(t.Context(), alice, aliceAvatar, time.Hour)
	require.NoError(t, err)
	payload, _, _ := strings.Cut(tokenOf(t, signedURL), ".")

	for _, token := range []string{"", "garbage", payload, payload + ".AAAA", "e30." + strings.Repeat("A", 43)} {
		_, _, err := fixture.service.DownloadSigned(t.Context(), aliceAvatar, token)
		require.ErrorIs(t, err, objects.ErrInvalidSignature, token)
	}
}

func TestASignedURLLastsBetweenOneSecondAndSevenDays(t *testing.T) {
	for _, lifetime := range []time.Duration{0, 7*24*time.Hour + time.Second} {
		fixture := newServiceFixture()
		uploadText(t, fixture.service, "avatars", "alice/me.png", "x")

		_, err := fixture.service.SignURL(t.Context(), alice, aliceAvatar, lifetime)

		var inputError *objects.InputError
		require.ErrorAs(t, err, &inputError)
		assert.Equal(t, "expires_in", inputError.Parameter)
	}
}

func TestSigningSeveralFilesReportsEachOneThatFails(t *testing.T) {
	fixture := newServiceFixture()
	uploadText(t, fixture.service, "avatars", "alice/me.png", "x")

	signed, err := fixture.service.SignURLs(t.Context(), alice, "avatars", []string{"alice/me.png", "missing.png", "../up"}, time.Hour)

	require.NoError(t, err)
	require.Len(t, signed, 3)
	assert.NotEmpty(t, signed[0].URL)
	assert.Equal(t, objects.SignedURL{Name: "missing.png", Error: "not_found"}, signed[1])
	assert.Equal(t, objects.SignedURL{Name: "../up", Error: objects.ReasonInvalidObjectName}, signed[2])
}

func TestASignedUploadRunsAsTheSigner(t *testing.T) {
	fixture := newServiceFixture()
	signer := objects.Caller{Role: objects.RoleAuthenticated, UserID: "alice-id", AppMetadata: `{"plan":"pro"}`}
	signed, err := fixture.service.SignUpload(t.Context(), signer, aliceAvatar, false)
	require.NoError(t, err)

	object, created, err := fixture.service.UploadSigned(t.Context(), signed.Token, objects.UploadRequest{Location: aliceAvatar, Content: strings.NewReader("png bytes")})

	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, int64(9), object.Size)
	assert.Equal(t, signer, fixture.metadata.lastPutCaller)
	assert.Equal(t, "/upload/sign/avatars/alice/me.png?token=secret-1", signed.URL)
}

func TestASignedUploadTokenServesOnce(t *testing.T) {
	fixture := newServiceFixture()
	signed, err := fixture.service.SignUpload(t.Context(), alice, aliceAvatar, true)
	require.NoError(t, err)
	upload := func() error {
		_, _, err := fixture.service.UploadSigned(t.Context(), signed.Token, objects.UploadRequest{Location: aliceAvatar, Content: strings.NewReader("x")})
		return err
	}

	require.NoError(t, upload())
	require.ErrorIs(t, upload(), objects.ErrInvalidSignature)
}

func TestSigningAnUploadDeletesExpiredTokens(t *testing.T) {
	fixture := newServiceFixture()
	_, err := fixture.service.SignUpload(t.Context(), alice, aliceAvatar, false)
	require.NoError(t, err)
	fixture.clock.Advance(time.Hour)
	_, err = fixture.service.SignUpload(t.Context(), alice, aliceAvatar, false)
	require.NoError(t, err)
	fixture.clock.Advance(time.Hour)

	_, err = fixture.service.SignUpload(t.Context(), alice, aliceAvatar, false)

	require.NoError(t, err)
	assert.Len(t, fixture.metadata.uploadTokens, 2, "the first token expired and is gone, the second one is still valid")
}

func TestASignedUploadTokenIsRefused(t *testing.T) {
	tests := []struct {
		name     string
		wait     time.Duration
		location objects.Location
	}{
		{name: "after two hours", wait: 2 * time.Hour, location: aliceAvatar},
		{name: "for another file", location: objects.Location{Bucket: "avatars", Name: "bob/me.png"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fixture := newServiceFixture()
			signed, err := fixture.service.SignUpload(t.Context(), alice, aliceAvatar, false)
			require.NoError(t, err)
			fixture.clock.Advance(test.wait)

			_, _, err = fixture.service.UploadSigned(t.Context(), signed.Token, objects.UploadRequest{Location: test.location, Content: strings.NewReader("x")})

			require.ErrorIs(t, err, objects.ErrInvalidSignature)
			assert.Empty(t, fixture.files.contents)
		})
	}
}

func TestASignedUploadReplacesOnlyWhenSignedTo(t *testing.T) {
	fixture := newServiceFixture()
	uploadText(t, fixture.service, "avatars", "alice/me.png", "old")
	signed, err := fixture.service.SignUpload(t.Context(), alice, aliceAvatar, false)
	require.NoError(t, err)

	_, _, err = fixture.service.UploadSigned(t.Context(), signed.Token, objects.UploadRequest{Location: aliceAvatar, Content: strings.NewReader("new"), Replace: true})

	require.ErrorIs(t, err, objects.ErrAlreadyExists)
}

func TestSigningAnUploadToAnUnknownBucketFails(t *testing.T) {
	service, _, _ := newService()

	_, err := service.SignUpload(t.Context(), alice, objects.Location{Bucket: "missing", Name: "me.png"}, false)

	require.ErrorIs(t, err, objects.ErrBucketNotFound)
}
