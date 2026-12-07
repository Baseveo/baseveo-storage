package objects_test

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"log/slog"
	"strconv"
	"time"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

var uploadedAt = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// memoryMetadata keeps descriptions in a map. refusal, when set, is returned by every call
// that acts for a caller, the way Postgres refuses a caller its policies do not allow.
type memoryMetadata struct {
	buckets map[string]objects.Bucket
	objects map[string]objects.Object
	refusal error
	calls   int
	// lastCaller is the caller of the last ListBuckets.
	lastCaller objects.Caller
}

func newMemoryMetadata() *memoryMetadata {
	return &memoryMetadata{
		buckets: map[string]objects.Bucket{"avatars": {ID: "avatars"}, "logos": {ID: "logos", Public: true}},
		objects: map[string]objects.Object{},
	}
}

func key(bucket, name string) string { return bucket + "/" + name }

func (metadata *memoryMetadata) CreateBucket(_ context.Context, _ objects.Caller, bucket objects.Bucket) (objects.Bucket, error) {
	metadata.calls++
	if metadata.refusal != nil {
		return objects.Bucket{}, metadata.refusal
	}
	if _, found := metadata.buckets[bucket.ID]; found {
		return objects.Bucket{}, objects.ErrAlreadyExists
	}
	bucket.CreatedAt = uploadedAt
	metadata.buckets[bucket.ID] = bucket
	return bucket, nil
}

func (metadata *memoryMetadata) ListBuckets(_ context.Context, caller objects.Caller) ([]objects.Bucket, error) {
	metadata.calls++
	metadata.lastCaller = caller
	return nil, metadata.refusal
}

func (metadata *memoryMetadata) DeleteBucket(_ context.Context, _ objects.Caller, id string) error {
	metadata.calls++
	if metadata.refusal != nil {
		return metadata.refusal
	}
	delete(metadata.buckets, id)
	return nil
}

func (metadata *memoryMetadata) PutObject(_ context.Context, _ objects.Caller, object objects.Object, replace bool) (objects.Object, string, error) {
	metadata.calls++
	if metadata.refusal != nil {
		return objects.Object{}, "", metadata.refusal
	}
	if _, found := metadata.buckets[object.Bucket]; !found {
		return objects.Object{}, "", objects.ErrBucketNotFound
	}
	previous, exists := metadata.objects[key(object.Bucket, object.Name)]
	if exists && !replace {
		return objects.Object{}, "", objects.ErrAlreadyExists
	}
	object.CreatedAt, object.UpdatedAt = uploadedAt, uploadedAt
	metadata.objects[key(object.Bucket, object.Name)] = object
	return object, previous.FileID, nil
}

func (metadata *memoryMetadata) GetObject(_ context.Context, _ objects.Caller, bucket, name string) (objects.Object, error) {
	metadata.calls++
	if metadata.refusal != nil {
		return objects.Object{}, metadata.refusal
	}
	object, found := metadata.objects[key(bucket, name)]
	if !found {
		return objects.Object{}, objects.ErrNotFound
	}
	return object, nil
}

func (metadata *memoryMetadata) GetPublicObject(_ context.Context, bucket, name string) (objects.Object, error) {
	metadata.calls++
	object, found := metadata.objects[key(bucket, name)]
	if !found || !metadata.buckets[bucket].Public {
		return objects.Object{}, objects.ErrNotFound
	}
	return object, nil
}

func (metadata *memoryMetadata) GetSignedObject(_ context.Context, bucket, name string) (objects.Object, error) {
	metadata.calls++
	object, found := metadata.objects[key(bucket, name)]
	if !found {
		return objects.Object{}, objects.ErrNotFound
	}
	return object, nil
}

func (metadata *memoryMetadata) DeleteObject(_ context.Context, _ objects.Caller, bucket, name string) (objects.Object, error) {
	metadata.calls++
	if metadata.refusal != nil {
		return objects.Object{}, metadata.refusal
	}
	object, found := metadata.objects[key(bucket, name)]
	if !found {
		return objects.Object{}, objects.ErrNotFound
	}
	delete(metadata.objects, key(bucket, name))
	return object, nil
}

func (metadata *memoryMetadata) ListObjects(_ context.Context, _ objects.Caller, _ string, _ objects.ListOptions) ([]objects.Object, error) {
	metadata.calls++
	return nil, metadata.refusal
}

// memoryFiles keeps contents in a map and records what was removed.
type memoryFiles struct {
	contents map[string][]byte
	removed  []string
}

func newMemoryFiles() *memoryFiles {
	return &memoryFiles{contents: map[string][]byte{}}
}

func (files *memoryFiles) Write(fileID string, content io.Reader) (int64, error) {
	data, err := io.ReadAll(content)
	if err != nil {
		return 0, err
	}
	files.contents[fileID] = data
	return int64(len(data)), nil
}

func (files *memoryFiles) Open(fileID string) (io.ReadSeekCloser, error) {
	data, found := files.contents[fileID]
	if !found {
		return nil, fs.ErrNotExist
	}
	return readSeekNopCloser{bytes.NewReader(data)}, nil
}

func (files *memoryFiles) Remove(fileID string) error {
	files.removed = append(files.removed, fileID)
	delete(files.contents, fileID)
	return nil
}

type readSeekNopCloser struct{ *bytes.Reader }

func (readSeekNopCloser) Close() error { return nil }

// sequentialFileIDs returns file-1, file-2... so tests know which ID each upload gets.
func sequentialFileIDs() func() string {
	next := 0
	return func() string {
		next++
		return "file-" + strconv.Itoa(next)
	}
}

var (
	alice     = objects.Caller{Role: objects.RoleAuthenticated, UserID: "alice-id"}
	discarded = slog.New(slog.DiscardHandler)
)

const gatewaySecret = "a gateway secret of at least 32 bytes"

// clock is a settable time, shared by a service and its signer.
type clock struct{ now time.Time }

func (clock *clock) Now() time.Time { return clock.now }

func newSigner(clock *clock) *objects.URLSigner {
	signer, err := objects.NewURLSigner(gatewaySecret, clock.Now)
	if err != nil {
		panic(err)
	}
	return signer
}

func newService() (*objects.Service, *memoryMetadata, *memoryFiles) {
	service, metadata, files, _ := newServiceWithClock()
	return service, metadata, files
}

func newServiceWithClock() (*objects.Service, *memoryMetadata, *memoryFiles, *clock) {
	metadata, files, now := newMemoryMetadata(), newMemoryFiles(), &clock{now: uploadedAt}
	return objects.NewService(metadata, files, newSigner(now), sequentialFileIDs(), discarded), metadata, files, now
}
