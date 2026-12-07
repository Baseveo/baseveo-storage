package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

// MoveObject renames a description the caller may update. The row keeps its owner and file.
func (metadata *Metadata) MoveObject(ctx context.Context, caller objects.Caller, from, to objects.Location) (objects.Object, error) {
	var object objects.Object
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		return transaction.QueryRow(ctx, `
			UPDATE storage.objects SET bucket_id = $3, name = $4, updated_at = now()
			WHERE bucket_id = $1 AND name = $2
			RETURNING `+objectColumns,
			from.Bucket, from.Name, to.Bucket, to.Name,
		).Scan(objectTargets(&object)...)
	})
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) && postgresError.Code == foreignKeyViolation {
		return objects.Object{}, objects.ErrBucketNotFound
	}
	if errors.As(err, &postgresError) && postgresError.Code == uniqueViolation {
		return objects.Object{}, objects.ErrAlreadyExists
	}
	return object, translateRead(err)
}

// DeleteObjects removes the named descriptions the caller may delete.
func (metadata *Metadata) DeleteObjects(ctx context.Context, caller objects.Caller, bucket string, names []string) ([]objects.Object, error) {
	var deleted []objects.Object
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		var err error
		deleted, err = deleteNamed(ctx, transaction, bucket, names)
		return err
	})
	return deleted, translate(err, nil)
}

// DeleteSomeObjects goes through the next limit names the caller can see, in byte order, and
// deletes those it may.
func (metadata *Metadata) DeleteSomeObjects(ctx context.Context, caller objects.Caller, bucket, after string, limit int) ([]objects.Object, string, error) {
	var (
		deleted []objects.Object
		next    string
	)
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		// COLLATE "C" in both places, so that > and ORDER BY agree whatever the database's
		// collation.
		rows, err := transaction.Query(ctx, `
			SELECT name FROM storage.objects
			WHERE bucket_id = $1 AND name COLLATE "C" > $2
			ORDER BY name COLLATE "C"
			LIMIT $3`,
			bucket, after, limit,
		)
		if err != nil {
			return err
		}
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if len(names) == limit {
			next = names[len(names)-1]
		}
		deleted, err = deleteNamed(ctx, transaction, bucket, names)
		return err
	})
	return deleted, next, translate(err, nil)
}

func deleteNamed(ctx context.Context, transaction pgx.Tx, bucket string, names []string) ([]objects.Object, error) {
	rows, err := transaction.Query(ctx,
		"DELETE FROM storage.objects WHERE bucket_id = $1 AND name = ANY($2) RETURNING "+objectColumns,
		bucket, names,
	)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (objects.Object, error) {
		var object objects.Object
		err := row.Scan(objectTargets(&object)...)
		return object, err
	})
}
