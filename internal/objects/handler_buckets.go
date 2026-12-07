package objects

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

type createBucketRequest struct {
	ID               string   `json:"id"`
	Public           bool     `json:"public"`
	FileSizeLimit    *int64   `json:"file_size_limit"`
	AllowedMimeTypes []string `json:"allowed_mime_types"`
}

// updateBucketRequest keeps the limits raw, to tell null (remove the limit) from a field left
// out (keep it).
type updateBucketRequest struct {
	Public           *bool           `json:"public"`
	FileSizeLimit    json.RawMessage `json:"file_size_limit"`
	AllowedMimeTypes json.RawMessage `json:"allowed_mime_types"`
}

func (handler *Handler) createBucket(writer http.ResponseWriter, request *http.Request, caller Caller) {
	var body createBucketRequest
	if !bodyDecoder.Decode(writer, request, &body) {
		return
	}
	bucket, err := handler.service.CreateBucket(request.Context(), caller, Bucket{
		ID: body.ID, Public: body.Public, FileSizeLimit: body.FileSizeLimit, AllowedMimeTypes: body.AllowedMimeTypes,
	})
	if errors.Is(err, ErrAlreadyExists) {
		writeError(writer, http.StatusConflict, errorResponse{
			Error: "already_exists", Reason: "bucket_exists", Message: fmt.Sprintf("bucket %q already exists", body.ID), Parameter: "id",
		})
		return
	}
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusCreated, bucket)
}

func (handler *Handler) listBuckets(writer http.ResponseWriter, request *http.Request, caller Caller) {
	buckets, err := handler.service.ListBuckets(request.Context(), caller)
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	if buckets == nil {
		buckets = []Bucket{} // an empty JSON array, not null
	}
	writeJSON(writer, http.StatusOK, buckets)
}

func (handler *Handler) getBucket(writer http.ResponseWriter, request *http.Request, caller Caller) {
	bucket, err := handler.service.GetBucket(request.Context(), caller, request.PathValue("bucket"))
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, bucket)
}

func (handler *Handler) updateBucket(writer http.ResponseWriter, request *http.Request, caller Caller) {
	var body updateBucketRequest
	if !bodyDecoder.Decode(writer, request, &body) {
		return
	}
	fileSizeLimit, err := optionalField[int64](body.FileSizeLimit, "file_size_limit", "an integer or null")
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	allowedMimeTypes, err := optionalField[[]string](body.AllowedMimeTypes, "allowed_mime_types", "an array of strings or null")
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	bucket, err := handler.service.UpdateBucket(request.Context(), caller, request.PathValue("bucket"), BucketUpdate{
		Public: body.Public, FileSizeLimit: fileSizeLimit, AllowedMimeTypes: allowedMimeTypes,
	})
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, bucket)
}

func (handler *Handler) deleteBucket(writer http.ResponseWriter, request *http.Request, caller Caller) {
	if err := handler.service.DeleteBucket(request.Context(), caller, request.PathValue("bucket")); err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) emptyBucket(writer http.ResponseWriter, request *http.Request, caller Caller) {
	deleted, err := handler.service.EmptyBucket(request.Context(), caller, request.PathValue("bucket"))
	if err != nil {
		handler.logger.InfoContext(request.Context(), "bucket partly emptied", "bucket", request.PathValue("bucket"), "deleted", deleted)
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]int{"deleted": deleted})
}

// optionalField reads a field that may be left out, set to null or set to a value of type T,
// described as description in the error.
func optionalField[T any](raw json.RawMessage, field, description string) (Optional[T], error) {
	if raw == nil {
		return Optional[T]{}, nil
	}
	var value *T
	if err := json.Unmarshal(raw, &value); err != nil {
		return Optional[T]{}, &InputError{
			Reason: "invalid_field_type", Parameter: field, Message: fmt.Sprintf("field %q must be %s", field, description),
		}
	}
	return Optional[T]{Set: true, Value: value}, nil
}
