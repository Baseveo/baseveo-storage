package objects

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
)

// Identity headers set by the gateway, which removes any value a client sends.
const (
	RoleHeader   = "X-Baseveo-Role"
	UserIDHeader = "X-Baseveo-User-Id"
	// UpsertHeader set to "true" lets an upload replace an existing object.
	UpsertHeader = "X-Upsert"
)

const (
	maximumJSONBodyBytes = 64 << 10
	defaultListLimit     = 100
	publicCacheControl   = "public, max-age=3600"
	privateCacheControl  = "private, no-cache"
)

// Handler serves the storage API.
type Handler struct {
	service     *Service
	maxFileSize int64
	logger      *slog.Logger
}

// NewHandler returns the storage API. Uploads larger than maxFileSize bytes are refused.
func NewHandler(service *Service, maxFileSize int64, logger *slog.Logger) *Handler {
	return &Handler{service: service, maxFileSize: maxFileSize, logger: logger}
}

// Register mounts the routes. They have no /storage/v1 prefix: the gateway strips it.
func (handler *Handler) Register(router *http.ServeMux) {
	router.HandleFunc("POST /bucket", handler.withCaller(handler.createBucket))
	router.HandleFunc("GET /bucket", handler.withCaller(handler.listBuckets))
	router.HandleFunc("DELETE /bucket/{bucket}", handler.withCaller(handler.deleteBucket))
	router.HandleFunc("POST /object/{bucket}/{name...}", handler.withCaller(handler.upload))
	router.HandleFunc("GET /object/{bucket}/{name...}", handler.withCaller(handler.download))
	router.HandleFunc("DELETE /object/{bucket}/{name...}", handler.withCaller(handler.remove))
	router.HandleFunc("GET /list/{bucket}", handler.withCaller(handler.list))
	// No identity needed: the gateway lets these through without an API key.
	router.HandleFunc("GET /public/{bucket}/{name...}", handler.downloadPublic)
}

type callerHandler func(writer http.ResponseWriter, request *http.Request, caller Caller)

func (handler *Handler) withCaller(next callerHandler) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		caller, identified := callerFrom(request)
		if !identified {
			writeError(writer, http.StatusUnauthorized, "missing_identity", "requests must come through the gateway")
			return
		}
		next(writer, request, caller)
	}
}

// callerFrom reads the identity the gateway set. Only the three API roles are accepted, so a
// request can never run as the service's own database user.
func callerFrom(request *http.Request) (Caller, bool) {
	caller := Caller{Role: request.Header.Get(RoleHeader), UserID: request.Header.Get(UserIDHeader)}
	switch caller.Role {
	case RoleAnonymous, RoleService:
		return Caller{Role: caller.Role}, true
	case RoleAuthenticated:
		return caller, caller.UserID != ""
	default:
		return Caller{}, false
	}
}

type createBucketRequest struct {
	ID     string `json:"id"`
	Public bool   `json:"public"`
}

func (handler *Handler) createBucket(writer http.ResponseWriter, request *http.Request, caller Caller) {
	var body createBucketRequest
	decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, maximumJSONBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		writeError(writer, http.StatusBadRequest, "invalid_input", `the body must be {"id": "...", "public": false}`)
		return
	}
	bucket, err := handler.service.CreateBucket(request.Context(), caller, Bucket{ID: body.ID, Public: body.Public})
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

func (handler *Handler) deleteBucket(writer http.ResponseWriter, request *http.Request, caller Caller) {
	if err := handler.service.DeleteBucket(request.Context(), caller, request.PathValue("bucket")); err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

func (handler *Handler) upload(writer http.ResponseWriter, request *http.Request, caller Caller) {
	if request.ContentLength > handler.maxFileSize {
		handler.writeFailure(writer, request, ErrFileTooLarge)
		return
	}
	object, created, err := handler.service.Upload(
		request.Context(),
		caller,
		request.PathValue("bucket"),
		request.PathValue("name"),
		request.Header.Get("Content-Type"),
		http.MaxBytesReader(writer, request.Body, handler.maxFileSize),
		request.Header.Get(UpsertHeader) == "true",
	)
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(writer, status, object)
}

func (handler *Handler) download(writer http.ResponseWriter, request *http.Request, caller Caller) {
	object, file, err := handler.service.Download(request.Context(), caller, request.PathValue("bucket"), request.PathValue("name"))
	handler.serveFile(writer, request, object, file, err, privateCacheControl)
}

func (handler *Handler) downloadPublic(writer http.ResponseWriter, request *http.Request) {
	object, file, err := handler.service.DownloadPublic(request.Context(), request.PathValue("bucket"), request.PathValue("name"))
	handler.serveFile(writer, request, object, file, err, publicCacheControl)
}

func (handler *Handler) serveFile(writer http.ResponseWriter, request *http.Request, object Object, file io.ReadSeekCloser, err error, cacheControl string) {
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	defer func() {
		if err := file.Close(); err != nil {
			handler.logger.Warn("file not closed", "bucket", object.Bucket, "name", object.Name, "error", err)
		}
	}()

	headers := writer.Header()
	headers.Set("Content-Type", object.ContentType)
	headers.Set("Cache-Control", cacheControl)
	headers.Set("X-Content-Type-Options", "nosniff")
	// Uploaded HTML or SVG is served from the API's origin: the sandbox keeps its scripts from
	// running there, where they could read the caller's session.
	headers.Set("Content-Security-Policy", "sandbox")
	// ServeContent answers Range and If-Modified-Since requests too.
	http.ServeContent(writer, request, object.Name, object.UpdatedAt, file)
}

func (handler *Handler) remove(writer http.ResponseWriter, request *http.Request, caller Caller) {
	object, err := handler.service.Delete(request.Context(), caller, request.PathValue("bucket"), request.PathValue("name"))
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, object)
}

func (handler *Handler) list(writer http.ResponseWriter, request *http.Request, caller Caller) {
	parameters := request.URL.Query()
	options := ListOptions{Prefix: parameters.Get("prefix"), Limit: defaultListLimit}
	for name, target := range map[string]*int{"limit": &options.Limit, "offset": &options.Offset} {
		value := parameters.Get(name)
		if value == "" {
			continue
		}
		parsed, err := strconv.Atoi(value)
		if err != nil {
			writeError(writer, http.StatusBadRequest, "invalid_input", name+" must be an integer")
			return
		}
		*target = parsed
	}

	objects, err := handler.service.List(request.Context(), caller, request.PathValue("bucket"), options)
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	if objects == nil {
		objects = []Object{} // an empty JSON array, not null
	}
	writeJSON(writer, http.StatusOK, objects)
}

type errorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func (handler *Handler) writeFailure(writer http.ResponseWriter, request *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, ErrFileTooLarge), errors.As(err, &tooLarge):
		writeError(writer, http.StatusRequestEntityTooLarge, "file_too_large", "the file is larger than "+strconv.FormatInt(handler.maxFileSize, 10)+" bytes")
	case errors.Is(err, ErrInvalidInput):
		writeError(writer, http.StatusBadRequest, "invalid_input", err.Error())
	case errors.Is(err, ErrNotFound):
		writeError(writer, http.StatusNotFound, "not_found", ErrNotFound.Error())
	case errors.Is(err, ErrBucketNotFound):
		writeError(writer, http.StatusNotFound, "bucket_not_found", ErrBucketNotFound.Error())
	case errors.Is(err, ErrBucketNotEmpty):
		writeError(writer, http.StatusConflict, "bucket_not_empty", "delete the bucket's objects first")
	case errors.Is(err, ErrAlreadyExists):
		writeError(writer, http.StatusConflict, "already_exists", "already exists; send "+UpsertHeader+": true to replace an object")
	case errors.Is(err, ErrPermissionDenied):
		writeError(writer, http.StatusForbidden, "permission_denied", err.Error())
	default:
		handler.logger.ErrorContext(request.Context(), "request failed", "method", request.Method, "path", request.URL.Path, "error", err)
		writeError(writer, http.StatusInternalServerError, "internal_error", "internal error")
	}
}

func writeError(writer http.ResponseWriter, status int, code, message string) {
	writeJSON(writer, status, errorResponse{Error: code, Message: message})
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.WriteHeader(status)
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		slog.Warn("response not written", "error", err)
	}
}
