package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

// GetBucket reads a bucket the caller may see.
func (metadata *Metadata) GetBucket(ctx context.Context, caller objects.Caller, id string) (objects.Bucket, error) {
	var bucket objects.Bucket
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		return transaction.QueryRow(ctx, "SELECT "+bucketColumns+" FROM storage.buckets WHERE id = $1", id).Scan(bucketTargets(&bucket)...)
	})
	return bucket, translateBucket(err)
}

// UpdateBucket changes the settings update sets. A limit set to nil is removed.
func (metadata *Metadata) UpdateBucket(ctx context.Context, caller objects.Caller, id string, update objects.BucketUpdate) (objects.Bucket, error) {
	var bucket objects.Bucket
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		return transaction.QueryRow(ctx, `
			UPDATE storage.buckets SET
				public = coalesce($2, public),
				file_size_limit = CASE WHEN $3 THEN $4 ELSE file_size_limit END,
				allowed_mime_types = CASE WHEN $5 THEN $6 ELSE allowed_mime_types END,
				updated_at = now()
			WHERE id = $1
			RETURNING `+bucketColumns,
			id, update.Public,
			update.FileSizeLimit.Set, update.FileSizeLimit.Value,
			update.AllowedMimeTypes.Set, update.AllowedMimeTypes.Value,
		).Scan(bucketTargets(&bucket)...)
	})
	return bucket, translateBucket(err)
}

// BucketLimits reads a bucket as the service's own user: its limits bind every caller, even
// one the project has not let read storage.buckets.
func (metadata *Metadata) BucketLimits(ctx context.Context, id string) (objects.Bucket, error) {
	var bucket objects.Bucket
	err := metadata.service.QueryRow(ctx, "SELECT "+bucketColumns+" FROM storage.buckets WHERE id = $1", id).Scan(bucketTargets(&bucket)...)
	return bucket, translateBucket(err)
}

func translateBucket(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return objects.ErrBucketNotFound
	}
	return translate(err, nil)
}
