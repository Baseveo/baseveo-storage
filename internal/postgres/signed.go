package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

// GetSignedObject reads the description whose contents are fileID, as the service's own user:
// the signature the service checked is the permission.
func (metadata *Metadata) GetSignedObject(ctx context.Context, location objects.Location, fileID string) (objects.Object, error) {
	var object objects.Object
	err := metadata.pool.QueryRow(ctx,
		"SELECT "+objectColumns+" FROM storage.objects WHERE bucket_id = $1 AND name = $2 AND file_id::text = $3",
		location.Bucket, location.Name, fileID,
	).Scan(objectTargets(&object)...)
	return object, translateRead(err)
}

// SaveUploadToken keeps a signed upload until it is used, and deletes in the same statement the
// tokens that expired before now: a token nobody uses would otherwise stay forever.
func (metadata *Metadata) SaveUploadToken(ctx context.Context, token objects.UploadToken, now time.Time) error {
	_, err := metadata.pool.Exec(ctx, `
		WITH expired AS (DELETE FROM storage.upload_tokens WHERE expires_at <= $10)
		INSERT INTO storage.upload_tokens
			(token_hash, bucket_id, name, upsert, role, user_id, user_metadata, app_metadata, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		token.Hash, token.Location.Bucket, token.Location.Name, token.Upsert,
		token.Caller.Role, token.Caller.UserID, token.Caller.UserMetadata, token.Caller.AppMetadata, token.ExpiresAt,
		now,
	)
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) && postgresError.Code == foreignKeyViolation {
		return objects.ErrBucketNotFound
	}
	return err
}

// UseUploadToken deletes the token, so it serves once, and returns it if it has not expired.
func (metadata *Metadata) UseUploadToken(ctx context.Context, hash []byte, now time.Time) (objects.UploadToken, error) {
	var token objects.UploadToken
	err := metadata.pool.QueryRow(ctx, `
		DELETE FROM storage.upload_tokens WHERE token_hash = $1
		RETURNING token_hash, bucket_id, name, upsert, role, user_id, user_metadata, app_metadata, expires_at`,
		hash,
	).Scan(&token.Hash, &token.Location.Bucket, &token.Location.Name, &token.Upsert,
		&token.Caller.Role, &token.Caller.UserID, &token.Caller.UserMetadata, &token.Caller.AppMetadata, &token.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return objects.UploadToken{}, objects.ErrInvalidSignature
	}
	if err != nil {
		return objects.UploadToken{}, err
	}
	if !now.Before(token.ExpiresAt) {
		return objects.UploadToken{}, objects.ErrInvalidSignature
	}
	return token, nil
}
