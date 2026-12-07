// Package objects stores files in buckets. File contents live in a Files store; their metadata
// lives in a Metadata store, where Postgres decides through grants and row level security what
// each caller may read, write or delete.
package objects

import (
	"context"
	"errors"
	"io"
	"time"
)

// Errors a caller can act on. Anything else is an internal error.
var (
	ErrNotFound         = errors.New("object not found")
	ErrBucketNotFound   = errors.New("bucket not found")
	ErrBucketNotEmpty   = errors.New("bucket is not empty")
	ErrAlreadyExists    = errors.New("already exists")
	ErrPermissionDenied = errors.New("permission denied")
	ErrInvalidInput     = errors.New("invalid input")
	ErrFileTooLarge     = errors.New("file too large")
)

// Roles a request can run as. The gateway sets the role; anything else is refused.
const (
	RoleAnonymous     = "anon"
	RoleAuthenticated = "authenticated"
	RoleService       = "service_role"
)

// Caller is who sends a request, as the gateway identified them.
type Caller struct {
	Role   string
	UserID string
	// UserMetadata and AppMetadata are the JSON objects of the caller's token, empty without one.
	UserMetadata string
	AppMetadata  string
}

// Bucket groups objects. Objects of a public bucket can be read by anyone with their URL.
type Bucket struct {
	ID        string    `json:"id"`
	Public    bool      `json:"public"`
	CreatedAt time.Time `json:"created_at"`
}

// Object describes a stored file.
type Object struct {
	Bucket      string    `json:"bucket"`
	Name        string    `json:"name"`
	Size        int64     `json:"size"`
	ContentType string    `json:"content_type"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// FileID names the contents in the Files store. It changes on every upload, so a
	// replaced file can be removed once the new metadata is committed.
	FileID string `json:"-"`
}

// ListOptions selects a page of objects.
type ListOptions struct {
	// Prefix keeps the objects whose name starts with it, such as "avatars/".
	Prefix string
	Limit  int
	Offset int
}

// Metadata keeps buckets and object descriptions. Every method runs as caller, so row level
// security decides what it sees; a row the caller may not see is reported as not found.
type Metadata interface {
	CreateBucket(ctx context.Context, caller Caller, bucket Bucket) (Bucket, error)
	ListBuckets(ctx context.Context, caller Caller) ([]Bucket, error)
	DeleteBucket(ctx context.Context, caller Caller, id string) error
	// PutObject records object and returns the FileID it replaced, or "" for a new object.
	// Without replace, an existing object gives ErrAlreadyExists.
	PutObject(ctx context.Context, caller Caller, object Object, replace bool) (Object, string, error)
	GetObject(ctx context.Context, caller Caller, bucket, name string) (Object, error)
	// GetPublicObject finds an object of a public bucket, whoever asks.
	GetPublicObject(ctx context.Context, bucket, name string) (Object, error)
	// GetSignedObject finds an object in any bucket, whoever asks: it serves signed URLs,
	// whose token is the permission.
	GetSignedObject(ctx context.Context, bucket, name string) (Object, error)
	// DeleteObject removes the description and returns it, with the FileID to remove.
	DeleteObject(ctx context.Context, caller Caller, bucket, name string) (Object, error)
	ListObjects(ctx context.Context, caller Caller, bucket string, options ListOptions) ([]Object, error)
}

// Files keeps file contents under opaque identifiers.
type Files interface {
	// Write stores content under fileID and returns its size. It stores nothing if content
	// fails to read, for example because it is larger than allowed.
	Write(fileID string, content io.Reader) (int64, error)
	Open(fileID string) (io.ReadSeekCloser, error)
	Remove(fileID string) error
}
