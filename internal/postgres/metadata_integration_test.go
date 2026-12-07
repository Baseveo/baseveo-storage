//go:build integration

package postgres_test

import (
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
	"github.com/baseveo/baseveo-storage/internal/postgres"
)

const (
	aliceID = "00000000-0000-4000-8000-00000000000a"
	bobID   = "00000000-0000-4000-8000-00000000000b"
)

var (
	service   = objects.Caller{Role: objects.RoleService}
	anonymous = objects.Caller{Role: objects.RoleAnonymous}
	alice     = objects.Caller{Role: objects.RoleAuthenticated, UserID: aliceID}
	bob       = objects.Caller{Role: objects.RoleAuthenticated, UserID: bobID}
)

// setUp migrates the disposable database named by BASEVEO_STORAGE_TEST_DATABASE_URL from an
// empty storage schema, with an avatars bucket where each user only reaches their own files.
func setUp(t *testing.T) (*pgxpool.Pool, *postgres.Metadata) {
	t.Helper()
	url := os.Getenv("BASEVEO_STORAGE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BASEVEO_STORAGE_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	_, err = pool.Exec(t.Context(), "DROP SCHEMA IF EXISTS storage CASCADE")
	require.NoError(t, err)
	require.NoError(t, postgres.Migrate(t.Context(), pool))
	_, err = pool.Exec(t.Context(), `
		CREATE POLICY own_avatars ON storage.objects FOR ALL TO authenticated
			USING (bucket_id = 'avatars' AND owner = baseveo.user_id())
			WITH CHECK (bucket_id = 'avatars' AND owner = baseveo.user_id())`)
	require.NoError(t, err)

	metadata := postgres.NewMetadata(pool, 5*time.Second)
	_, err = metadata.CreateBucket(t.Context(), service, objects.Bucket{ID: "avatars"})
	require.NoError(t, err)
	_, err = metadata.CreateBucket(t.Context(), service, objects.Bucket{ID: "logos", Public: true})
	require.NoError(t, err)
	return pool, metadata
}

func object(bucket, name, fileID string) objects.Object {
	return objects.Object{Bucket: bucket, Name: name, FileID: fileID, Size: 3, ContentType: "text/plain"}
}

func TestMigrateCanRunTwice(t *testing.T) {
	pool, _ := setUp(t)

	err := postgres.Migrate(t.Context(), pool)

	assert.NoError(t, err)
}

func TestOnlyTheServiceRoleManagesBuckets(t *testing.T) {
	_, metadata := setUp(t)

	_, err := metadata.CreateBucket(t.Context(), alice, objects.Bucket{ID: "mine"})

	require.ErrorIs(t, err, objects.ErrPermissionDenied)
	buckets, err := metadata.ListBuckets(t.Context(), alice)
	require.NoError(t, err)
	assert.Len(t, buckets, 2)
}

func TestPoliciesDecideWhoReachesAnObject(t *testing.T) {
	_, metadata := setUp(t)
	_, _, err := metadata.PutObject(t.Context(), alice, object("avatars", "alice/me.png", "10000000-0000-4000-8000-000000000001"), false)
	require.NoError(t, err)

	_, aliceErr := metadata.GetObject(t.Context(), alice, "avatars", "alice/me.png")
	_, bobErr := metadata.GetObject(t.Context(), bob, "avatars", "alice/me.png")
	_, bobDeleteErr := metadata.DeleteObject(t.Context(), bob, "avatars", "alice/me.png")
	_, serviceErr := metadata.GetObject(t.Context(), service, "avatars", "alice/me.png")

	require.NoError(t, aliceErr)
	require.ErrorIs(t, bobErr, objects.ErrNotFound)
	require.ErrorIs(t, bobDeleteErr, objects.ErrNotFound)
	assert.NoError(t, serviceErr)
}

func TestSignedReadsReachAnyBucketWithoutAPolicy(t *testing.T) {
	_, metadata := setUp(t)
	_, _, err := metadata.PutObject(t.Context(), alice, object("avatars", "alice/me.png", "10000000-0000-4000-8000-000000000011"), false)
	require.NoError(t, err)

	found, err := metadata.GetSignedObject(t.Context(), "avatars", "alice/me.png")
	_, missingErr := metadata.GetSignedObject(t.Context(), "avatars", "alice/missing.png")

	require.NoError(t, err)
	assert.Equal(t, "10000000-0000-4000-8000-000000000011", found.FileID)
	require.ErrorIs(t, missingErr, objects.ErrNotFound)
}

func TestPoliciesReadTheCallersAppMetadata(t *testing.T) {
	pool, metadata := setUp(t)
	_, err := pool.Exec(t.Context(), `
		CREATE POLICY paying_readers ON storage.objects FOR SELECT TO authenticated
			USING (bucket_id = 'reports' AND baseveo.app_metadata()->>'plan' = 'pro')`)
	require.NoError(t, err)
	_, err = metadata.CreateBucket(t.Context(), service, objects.Bucket{ID: "reports"})
	require.NoError(t, err)
	_, _, err = metadata.PutObject(t.Context(), service, object("reports", "q4.pdf", "10000000-0000-4000-8000-000000000009"), false)
	require.NoError(t, err)
	paying := objects.Caller{Role: objects.RoleAuthenticated, UserID: aliceID, AppMetadata: `{"plan":"pro"}`}
	free := objects.Caller{Role: objects.RoleAuthenticated, UserID: aliceID, AppMetadata: `{"plan":"free"}`}

	_, payingErr := metadata.GetObject(t.Context(), paying, "reports", "q4.pdf")
	_, freeErr := metadata.GetObject(t.Context(), free, "reports", "q4.pdf")

	require.NoError(t, payingErr)
	require.ErrorIs(t, freeErr, objects.ErrNotFound)
}

func TestWritesOutsideThePoliciesAreRefused(t *testing.T) {
	tests := []struct {
		name   string
		caller objects.Caller
		bucket string
	}{
		{name: "anonymous", caller: anonymous, bucket: "avatars"},
		{name: "bucket without policy", caller: alice, bucket: "logos"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, metadata := setUp(t)

			_, _, err := metadata.PutObject(t.Context(), test.caller, object(test.bucket, "x.txt", "10000000-0000-4000-8000-000000000002"), false)

			var refusal *objects.DatabaseError
			require.ErrorAs(t, err, &refusal)
			require.ErrorIs(t, err, objects.ErrPermissionDenied)
			assert.Equal(t, "42501", refusal.Code)
			assert.NotEmpty(t, refusal.Message)
		})
	}
}

func TestReplacingAnObjectReturnsTheContentsItReplaced(t *testing.T) {
	_, metadata := setUp(t)
	first, replaced, err := metadata.PutObject(t.Context(), alice, object("avatars", "me.png", "10000000-0000-4000-8000-000000000003"), false)
	require.NoError(t, err)
	require.Empty(t, replaced)

	_, _, duplicateErr := metadata.PutObject(t.Context(), alice, object("avatars", "me.png", "10000000-0000-4000-8000-000000000004"), false)
	second, replaced, err := metadata.PutObject(t.Context(), alice, object("avatars", "me.png", "10000000-0000-4000-8000-000000000005"), true)

	require.ErrorIs(t, duplicateErr, objects.ErrAlreadyExists)
	require.NoError(t, err)
	assert.Equal(t, first.FileID, replaced)
	assert.Equal(t, "10000000-0000-4000-8000-000000000005", second.FileID)
	assert.Equal(t, first.CreatedAt, second.CreatedAt)
}

func TestUploadingToAMissingBucketSaysSo(t *testing.T) {
	_, metadata := setUp(t)

	_, _, err := metadata.PutObject(t.Context(), service, object("missing", "x.txt", "10000000-0000-4000-8000-000000000006"), false)

	assert.ErrorIs(t, err, objects.ErrBucketNotFound)
}

func TestABucketWithObjectsCannotBeDeleted(t *testing.T) {
	_, metadata := setUp(t)
	_, _, err := metadata.PutObject(t.Context(), service, object("logos", "logo.png", "10000000-0000-4000-8000-000000000007"), false)
	require.NoError(t, err)

	notEmptyErr := metadata.DeleteBucket(t.Context(), service, "logos")
	missingErr := metadata.DeleteBucket(t.Context(), service, "missing")

	require.ErrorIs(t, notEmptyErr, objects.ErrBucketNotEmpty)
	assert.ErrorIs(t, missingErr, objects.ErrBucketNotFound)
}

func TestOnlyPublicBucketsServeObjectsToAnyone(t *testing.T) {
	_, metadata := setUp(t)
	_, _, err := metadata.PutObject(t.Context(), service, object("logos", "logo.png", "10000000-0000-4000-8000-000000000008"), false)
	require.NoError(t, err)
	_, _, err = metadata.PutObject(t.Context(), service, object("avatars", "secret.png", "10000000-0000-4000-8000-000000000009"), false)
	require.NoError(t, err)

	_, publicErr := metadata.GetPublicObject(t.Context(), "logos", "logo.png")
	_, privateErr := metadata.GetPublicObject(t.Context(), "avatars", "secret.png")

	require.NoError(t, publicErr)
	assert.ErrorIs(t, privateErr, objects.ErrNotFound)
}

func TestListMatchesThePrefixLiterally(t *testing.T) {
	_, metadata := setUp(t)
	stored := []objects.Object{
		object("avatars", "100%/a.txt", "20000000-0000-4000-8000-000000000001"),
		object("avatars", "100x/b.txt", "20000000-0000-4000-8000-000000000002"),
		object("avatars", "100%/c.txt", "20000000-0000-4000-8000-000000000003"),
	}
	for _, each := range stored {
		_, _, err := metadata.PutObject(t.Context(), alice, each, false)
		require.NoError(t, err)
	}

	found, err := metadata.ListObjects(t.Context(), alice, "avatars", objects.ListOptions{Prefix: "100%/", Limit: 10})

	require.NoError(t, err)
	require.Len(t, found, 2)
	assert.Equal(t, "100%/a.txt", found[0].Name)
	assert.Equal(t, "100%/c.txt", found[1].Name)
}
