//go:build integration

package postgres_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/postgres"
)

const (
	testProjectOwner     = "storage_tests_project_owner"
	testPlatformRole     = "storage_tests_platform"
	testPlatformPassword = "storage-tests-platform-password"
)

// platformPool connects as a login role laid out as baseveo-infra's baseveo_platform, while
// testProjectOwner owns the database and is a member of the request roles, as baseveo_api is. The superuser pool restores the
// database owner and removes the schemas the role created afterwards.
func platformPool(t *testing.T) (superuser *pgxpool.Pool, platform *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv("BASEVEO_STORAGE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BASEVEO_STORAGE_TEST_DATABASE_URL is not set")
	}
	superuser, err := pgxpool.New(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(superuser.Close)

	var database, previousOwner string
	require.NoError(t, superuser.QueryRow(t.Context(),
		"SELECT current_database(), datdba::regrole::text FROM pg_database WHERE datname = current_database()",
	).Scan(&database, &previousOwner))
	_, err = superuser.Exec(t.Context(), `
		DROP SCHEMA IF EXISTS storage CASCADE;
		DROP SCHEMA IF EXISTS baseveo CASCADE;
		DO $$
		BEGIN
			IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'anon') THEN
				CREATE ROLE anon NOLOGIN;
			END IF;
			IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'authenticated') THEN
				CREATE ROLE authenticated NOLOGIN;
			END IF;
			IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'service_role') THEN
				CREATE ROLE service_role NOLOGIN BYPASSRLS;
			END IF;
			IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '`+testProjectOwner+`') THEN
				CREATE ROLE `+testProjectOwner+` NOLOGIN;
			END IF;
			IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '`+testPlatformRole+`') THEN
				CREATE ROLE `+testPlatformRole+` LOGIN PASSWORD '`+testPlatformPassword+`';
			END IF;
		END
		$$;
		GRANT anon, authenticated, service_role TO `+testPlatformRole+` WITH ADMIN OPTION;
		GRANT `+testProjectOwner+` TO `+testPlatformRole+`;
		GRANT anon, authenticated, service_role TO `+testProjectOwner+`;
		GRANT CREATE ON DATABASE "`+database+`" TO `+testPlatformRole+`;
		ALTER DATABASE "`+database+`" OWNER TO `+testProjectOwner)
	require.NoError(t, err)
	t.Cleanup(func() {
		// t.Context is already canceled when cleanups run.
		_, cleanupErr := superuser.Exec(context.Background(), `
			DROP SCHEMA IF EXISTS storage CASCADE;
			DROP SCHEMA IF EXISTS baseveo CASCADE;
			ALTER DATABASE "`+database+`" OWNER TO `+previousOwner)
		assert.NoError(t, cleanupErr)
	})

	settings := superuser.Config().Copy()
	settings.ConnConfig.User = testPlatformRole
	settings.ConnConfig.Password = testPlatformPassword
	platform, err = pgxpool.NewWithConfig(t.Context(), settings)
	require.NoError(t, err)
	t.Cleanup(platform.Close)
	return superuser, platform
}

func TestProjectsOwnTheObjectsTableWhenThePlatformMigrates(t *testing.T) {
	superuser, platform := platformPool(t)

	err := postgres.Migrate(t.Context(), platform)

	require.NoError(t, err)
	var objectsOwner, schemaOwner, tokensOwner string
	var projectCanCreate bool
	require.NoError(t, superuser.QueryRow(t.Context(), `
		SELECT (SELECT relowner::regrole::text FROM pg_class WHERE oid = 'storage.objects'::regclass),
		       (SELECT nspowner::regrole::text FROM pg_namespace WHERE nspname = 'storage'),
		       (SELECT relowner::regrole::text FROM pg_class WHERE oid = 'storage.upload_tokens'::regclass),
		       has_schema_privilege($1, 'storage', 'CREATE')`, testProjectOwner,
	).Scan(&objectsOwner, &schemaOwner, &tokensOwner, &projectCanCreate))
	assert.Equal(t, testProjectOwner, objectsOwner)
	assert.Equal(t, testPlatformRole, schemaOwner)
	assert.Equal(t, testPlatformRole, tokensOwner)
	assert.False(t, projectCanCreate)
}

func TestTheProjectOwnerWritesPoliciesOnObjects(t *testing.T) {
	superuser, platform := platformPool(t)
	require.NoError(t, postgres.Migrate(t.Context(), platform))

	_, err := superuser.Exec(t.Context(), `
		SET ROLE `+testProjectOwner+`;
		CREATE POLICY own_files ON storage.objects FOR SELECT TO authenticated USING (owner = baseveo.user_id());
		RESET ROLE`)

	assert.NoError(t, err)
}

func TestMigrateTwiceKeepsTheProjectOwner(t *testing.T) {
	superuser, platform := platformPool(t)
	require.NoError(t, postgres.Migrate(t.Context(), platform))

	err := postgres.Migrate(t.Context(), platform)

	require.NoError(t, err)
	var objectsOwner string
	require.NoError(t, superuser.QueryRow(t.Context(),
		"SELECT relowner::regrole::text FROM pg_class WHERE oid = 'storage.objects'::regclass").Scan(&objectsOwner))
	assert.Equal(t, testProjectOwner, objectsOwner)
}
