// Package postgres implements objects.Metadata on the storage schema. Every query that acts for
// a caller runs as the caller's role, so grants and row level security decide what it may do.
package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/baseveo/baseveo-go/callerrole"
	"github.com/baseveo/baseveo-storage/internal/objects"
)

const (
	objectColumns = "bucket_id, name, size, content_type, cache_control, user_metadata, created_at, updated_at, file_id::text"
	bucketColumns = "id, public, file_size_limit, allowed_mime_types, created_at, updated_at"
)

// Metadata stores buckets and object descriptions in Postgres.
type Metadata struct {
	// requests connects as a login role that can only switch to the request roles: a caller's
	// work runs there, with the project's policies, and a RESET ROLE in them stops at it.
	requests *pgxpool.Pool
	// service connects as the owner of the storage schema, for the service's own queries:
	// signed links, upload tokens, public files and orphan files. They run no project SQL.
	service          *pgxpool.Pool
	statementTimeout time.Duration
}

// NewMetadata returns the store. Each query is cancelled after statementTimeout.
func NewMetadata(requests, service *pgxpool.Pool, statementTimeout time.Duration) *Metadata {
	return &Metadata{requests: requests, service: service, statementTimeout: statementTimeout}
}

// CreateBucket inserts a bucket; ErrAlreadyExists if its ID is taken.
func (metadata *Metadata) CreateBucket(ctx context.Context, caller objects.Caller, bucket objects.Bucket) (objects.Bucket, error) {
	var created objects.Bucket
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		return transaction.QueryRow(ctx,
			"INSERT INTO storage.buckets (id, public, file_size_limit, allowed_mime_types) VALUES ($1, $2, $3, $4) RETURNING "+bucketColumns,
			bucket.ID, bucket.Public, bucket.FileSizeLimit, bucket.AllowedMimeTypes,
		).Scan(bucketTargets(&created)...)
	})
	return created, translate(err, objects.ErrAlreadyExists)
}

// ListBuckets lists the buckets the caller may read, by ID.
func (metadata *Metadata) ListBuckets(ctx context.Context, caller objects.Caller) ([]objects.Bucket, error) {
	var buckets []objects.Bucket
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		rows, err := transaction.Query(ctx, "SELECT "+bucketColumns+" FROM storage.buckets ORDER BY id")
		if err != nil {
			return err
		}
		buckets, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (objects.Bucket, error) {
			var bucket objects.Bucket
			err := row.Scan(bucketTargets(&bucket)...)
			return bucket, err
		})
		return err
	})
	return buckets, translate(err, nil)
}

// DeleteBucket deletes an empty bucket; ErrBucketNotEmpty while it holds objects.
func (metadata *Metadata) DeleteBucket(ctx context.Context, caller objects.Caller, id string) error {
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		var deleted string
		return transaction.QueryRow(ctx, "DELETE FROM storage.buckets WHERE id = $1 RETURNING id", id).Scan(&deleted)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return objects.ErrBucketNotFound
	}
	return translate(err, objects.ErrBucketNotEmpty)
}

// PutObject inserts the description, or with replace overwrites an existing one. RETURNING
// old.file_id (Postgres 18) gives the contents the update replaced, NULL for an insert.
func (metadata *Metadata) PutObject(ctx context.Context, caller objects.Caller, object objects.Object, replace bool) (objects.Object, string, error) {
	statement := `
		INSERT INTO storage.objects (bucket_id, name, file_id, size, content_type, cache_control, user_metadata)
		VALUES ($1, $2, $3, $4, $5, $6, coalesce(nullif($7, ''), '{}')::jsonb)`
	if replace {
		statement += `
		ON CONFLICT (bucket_id, name) DO UPDATE SET
			file_id = excluded.file_id,
			size = excluded.size,
			content_type = excluded.content_type,
			cache_control = excluded.cache_control,
			user_metadata = excluded.user_metadata,
			updated_at = now()`
	}
	statement += " RETURNING " + objectColumns + ", coalesce(old.file_id::text, '')"

	var (
		stored         objects.Object
		replacedFileID string
	)
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		return transaction.QueryRow(ctx, statement,
			object.Bucket, object.Name, object.FileID, object.Size, object.ContentType, object.CacheControl, string(object.UserMetadata),
		).Scan(append(objectTargets(&stored), &replacedFileID)...)
	})
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) && postgresError.Code == foreignKeyViolation {
		return objects.Object{}, "", objects.ErrBucketNotFound
	}
	if err != nil {
		return objects.Object{}, "", translate(err, objects.ErrAlreadyExists)
	}
	return stored, replacedFileID, nil
}

// GetObject reads a description the caller may see.
func (metadata *Metadata) GetObject(ctx context.Context, caller objects.Caller, bucket, name string) (objects.Object, error) {
	var object objects.Object
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		return transaction.QueryRow(ctx,
			"SELECT "+objectColumns+" FROM storage.objects WHERE bucket_id = $1 AND name = $2",
			bucket, name,
		).Scan(objectTargets(&object)...)
	})
	return object, translateRead(err)
}

// GetPublicObject reads a description from a public bucket. It runs as the service's own user,
// without a caller role: being in a public bucket is the permission.
func (metadata *Metadata) GetPublicObject(ctx context.Context, bucket, name string) (objects.Object, error) {
	var object objects.Object
	err := metadata.service.QueryRow(ctx, `
		SELECT `+objectColumns+`
		FROM storage.objects
		WHERE bucket_id = $1 AND name = $2
		  AND bucket_id IN (SELECT id FROM storage.buckets WHERE public)`,
		bucket, name,
	).Scan(objectTargets(&object)...)
	return object, translateRead(err)
}

// DeleteObject removes a description the caller may delete and returns it.
func (metadata *Metadata) DeleteObject(ctx context.Context, caller objects.Caller, bucket, name string) (objects.Object, error) {
	var object objects.Object
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		return transaction.QueryRow(ctx,
			"DELETE FROM storage.objects WHERE bucket_id = $1 AND name = $2 RETURNING "+objectColumns,
			bucket, name,
		).Scan(objectTargets(&object)...)
	})
	return object, translateRead(err)
}

// ListObjects lists the descriptions the caller may see in bucket, by name.
func (metadata *Metadata) ListObjects(ctx context.Context, caller objects.Caller, bucket string, options objects.ListOptions) ([]objects.Object, error) {
	var found []objects.Object
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		// starts_with, not LIKE: a prefix holding % or _ must match literally.
		rows, err := transaction.Query(ctx, `
			SELECT `+objectColumns+`
			FROM storage.objects
			WHERE bucket_id = $1 AND starts_with(name, $2)
			ORDER BY name
			LIMIT $3 OFFSET $4`,
			bucket, options.Prefix, options.Limit, options.Offset,
		)
		if err != nil {
			return err
		}
		found, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (objects.Object, error) {
			var object objects.Object
			err := row.Scan(objectTargets(&object)...)
			return object, err
		})
		return err
	})
	return found, translate(err, nil)
}

// asCaller runs work in its own transaction, as the caller's role and with the caller's
// identity visible to policies through baseveo.user_id() and baseveo.role().
func (metadata *Metadata) asCaller(ctx context.Context, caller objects.Caller, work func(pgx.Tx) error) error {
	return callerrole.Run(ctx, metadata.requests, callerrole.Caller(caller), metadata.statementTimeout, work)
}

func objectTargets(object *objects.Object) []any {
	return []any{&object.Bucket, &object.Name, &object.Size, &object.ContentType, &object.CacheControl, &object.UserMetadata, &object.CreatedAt, &object.UpdatedAt, &object.FileID}
}

func bucketTargets(bucket *objects.Bucket) []any {
	return []any{&bucket.ID, &bucket.Public, &bucket.FileSizeLimit, &bucket.AllowedMimeTypes, &bucket.CreatedAt, &bucket.UpdatedAt}
}

const (
	insufficientPrivilege = "42501"
	uniqueViolation       = "23505"
	foreignKeyViolation   = "23503"
	checkViolation        = "23514"
)

// translateRead reports a missing row, or one the caller may not see, as not found: the
// caller cannot tell the two apart.
func translateRead(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return objects.ErrNotFound
	}
	return translate(err, nil)
}

// translate turns refusals from Postgres into objects errors. conflict is what a unique or
// foreign key violation means for the statement, or nil if it cannot happen.
func translate(err error, conflict error) error {
	var postgresError *pgconn.PgError
	if !errors.As(err, &postgresError) {
		return err
	}
	switch postgresError.Code {
	case insufficientPrivilege:
		return refusal(objects.ErrPermissionDenied, postgresError)
	case uniqueViolation, foreignKeyViolation:
		if conflict != nil {
			return conflict
		}
	case checkViolation:
		return refusal(objects.ErrInvalidInput, postgresError)
	}
	return err
}

// refusal keeps what Postgres said about the refusal, for the client to see.
// Detail is left out: it quotes row values, which row level security may hide from the caller.
func refusal(kind error, postgresError *pgconn.PgError) error {
	return &objects.DatabaseError{
		Kind:       kind,
		Code:       postgresError.Code,
		Message:    postgresError.Message,
		Hint:       postgresError.Hint,
		Table:      postgresError.TableName,
		Column:     postgresError.ColumnName,
		Constraint: postgresError.ConstraintName,
	}
}
