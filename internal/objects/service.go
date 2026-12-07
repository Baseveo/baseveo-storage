package objects

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"strings"
	"time"
)

const maximumListLimit = 1000

// Service keeps file contents and their metadata consistent: contents are written before the
// metadata that points to them, and removed only after that metadata is gone.
type Service struct {
	metadata  Metadata
	files     Files
	signer    *URLSigner
	newFileID func() string
	logger    *slog.Logger
}

// NewService returns a service storing contents in files and descriptions in metadata, and
// signing URLs with signer. newFileID must return a new unique identifier on each call.
func NewService(metadata Metadata, files Files, signer *URLSigner, newFileID func() string, logger *slog.Logger) *Service {
	return &Service{metadata: metadata, files: files, signer: signer, newFileID: newFileID, logger: logger}
}

// SignedURL lets anyone who holds it download one object until ExpiresAt.
type SignedURL struct {
	// Path is the URL under the storage API, query included, such as
	// /signed/avatars/alice/me.png?token=...
	Path      string    `json:"signed_path"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Sign returns a URL that downloads bucket/name without a key for lifetimeSeconds, if the
// caller may read the object now. Whoever holds the URL can then read it until it expires,
// even if the policies change: the signer decides who gets it.
func (service *Service) Sign(ctx context.Context, caller Caller, bucket, name string, lifetimeSeconds int) (SignedURL, error) {
	if err := checkLocation(bucket, name); err != nil {
		return SignedURL{}, err
	}
	if lifetimeSeconds < minimumSignedURLLifetime || lifetimeSeconds > maximumSignedURLLifetime {
		return SignedURL{}, &InputError{
			Reason: ReasonOutOfRange, Parameter: "expires_in",
			Message: fmt.Sprintf("expires_in must be between %d and %d seconds", minimumSignedURLLifetime, maximumSignedURLLifetime),
		}
	}
	if _, err := service.metadata.GetObject(ctx, caller, bucket, name); err != nil {
		return SignedURL{}, err
	}
	token, expiresAt := service.signer.Sign(bucket, name, time.Duration(lifetimeSeconds)*time.Second)
	return SignedURL{Path: signedPath(bucket, name, token), ExpiresAt: expiresAt}, nil
}

// DownloadSigned opens bucket/name for whoever presents a valid token from Sign. The caller
// must close the file.
func (service *Service) DownloadSigned(ctx context.Context, bucket, name, token string) (Object, io.ReadSeekCloser, error) {
	if err := checkLocation(bucket, name); err != nil {
		return Object{}, nil, err
	}
	if err := service.signer.Verify(bucket, name, token); err != nil {
		return Object{}, nil, err
	}
	object, err := service.metadata.GetSignedObject(ctx, bucket, name)
	if err != nil {
		return Object{}, nil, err
	}
	return service.open(object)
}

// signedPath escapes each segment of name, so that a name holding ?, # or % stays one path.
func signedPath(bucket, name, token string) string {
	segments := strings.Split(name, "/")
	for index, segment := range segments {
		segments[index] = url.PathEscape(segment)
	}
	return "/signed/" + bucket + "/" + strings.Join(segments, "/") + "?" + url.Values{"token": {token}}.Encode()
}

// CreateBucket creates a bucket. Only callers with the right to insert into storage.buckets
// may, which by default means the service role.
func (service *Service) CreateBucket(ctx context.Context, caller Caller, bucket Bucket) (Bucket, error) {
	if err := CheckBucketID(bucket.ID); err != nil {
		var inputError *InputError
		if errors.As(err, &inputError) {
			// Here the ID comes from the "id" field of the body, not from the path.
			inputError.Parameter = "id"
		}
		return Bucket{}, err
	}
	return service.metadata.CreateBucket(ctx, caller, bucket)
}

// ListBuckets lists the buckets the caller can see.
func (service *Service) ListBuckets(ctx context.Context, caller Caller) ([]Bucket, error) {
	return service.metadata.ListBuckets(ctx, caller)
}

// DeleteBucket deletes an empty bucket.
func (service *Service) DeleteBucket(ctx context.Context, caller Caller, id string) error {
	if err := CheckBucketID(id); err != nil {
		return err
	}
	return service.metadata.DeleteBucket(ctx, caller, id)
}

// Upload stores content as bucket/name. With replace, an existing object is overwritten;
// created reports whether the object is new.
func (service *Service) Upload(ctx context.Context, caller Caller, bucket, name, contentType string, content io.Reader, replace bool) (object Object, created bool, err error) {
	if err := checkLocation(bucket, name); err != nil {
		return Object{}, false, err
	}
	contentType, err = NormalizeContentType(contentType)
	if err != nil {
		return Object{}, false, err
	}

	fileID := service.newFileID()
	size, err := service.files.Write(fileID, content)
	if err != nil {
		return Object{}, false, err
	}

	stored, replacedFileID, err := service.metadata.PutObject(ctx, caller, Object{
		Bucket:      bucket,
		Name:        name,
		Size:        size,
		ContentType: contentType,
		FileID:      fileID,
	}, replace)
	if err != nil {
		// Refused or failed: nothing points to the new contents.
		service.remove(fileID)
		return Object{}, false, err
	}
	if replacedFileID != "" {
		service.remove(replacedFileID)
	}
	return stored, replacedFileID == "", nil
}

// Download opens bucket/name if the caller may read it. The caller must close the file.
func (service *Service) Download(ctx context.Context, caller Caller, bucket, name string) (Object, io.ReadSeekCloser, error) {
	if err := checkLocation(bucket, name); err != nil {
		return Object{}, nil, err
	}
	object, err := service.metadata.GetObject(ctx, caller, bucket, name)
	if err != nil {
		return Object{}, nil, err
	}
	return service.open(object)
}

// DownloadPublic opens bucket/name if bucket is public, for anyone.
func (service *Service) DownloadPublic(ctx context.Context, bucket, name string) (Object, io.ReadSeekCloser, error) {
	if err := checkLocation(bucket, name); err != nil {
		return Object{}, nil, err
	}
	object, err := service.metadata.GetPublicObject(ctx, bucket, name)
	if err != nil {
		return Object{}, nil, err
	}
	return service.open(object)
}

// Delete removes bucket/name if the caller may delete it.
func (service *Service) Delete(ctx context.Context, caller Caller, bucket, name string) (Object, error) {
	if err := checkLocation(bucket, name); err != nil {
		return Object{}, err
	}
	object, err := service.metadata.DeleteObject(ctx, caller, bucket, name)
	if err != nil {
		return Object{}, err
	}
	service.remove(object.FileID)
	return object, nil
}

// List returns the objects of bucket the caller can see, ordered by name.
func (service *Service) List(ctx context.Context, caller Caller, bucket string, options ListOptions) ([]Object, error) {
	if err := CheckBucketID(bucket); err != nil {
		return nil, err
	}
	if options.Limit <= 0 || options.Limit > maximumListLimit {
		return nil, &InputError{Reason: ReasonOutOfRange, Parameter: "limit", Message: fmt.Sprintf("limit must be between 1 and %d", maximumListLimit)}
	}
	if options.Offset < 0 {
		return nil, &InputError{Reason: ReasonOutOfRange, Parameter: "offset", Message: "offset must not be negative"}
	}
	return service.metadata.ListObjects(ctx, caller, bucket, options)
}

func (service *Service) open(object Object) (Object, io.ReadSeekCloser, error) {
	file, err := service.files.Open(object.FileID)
	if errors.Is(err, fs.ErrNotExist) {
		// Deleted between reading the metadata and opening the contents.
		return Object{}, nil, ErrNotFound
	}
	if err != nil {
		return Object{}, nil, fmt.Errorf("open contents of %s/%s: %w", object.Bucket, object.Name, err)
	}
	return object, file, nil
}

// remove deletes contents nothing points to any more. A failure leaves an orphan file, which
// wastes space but cannot be reached, so the request still succeeds.
func (service *Service) remove(fileID string) {
	if err := service.files.Remove(fileID); err != nil && !errors.Is(err, fs.ErrNotExist) {
		service.logger.Error("orphan file left on disk", "file_id", fileID, "error", err)
	}
}

func checkLocation(bucket, name string) error {
	if err := CheckBucketID(bucket); err != nil {
		return err
	}
	return CheckObjectName(name)
}
