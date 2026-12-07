package objects

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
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

// Routes returns the API. Its routes have no /storage/v1 prefix: the gateway strips it.
// Requests no route serves get a JSON error like every other error of the API.
func (handler *Handler) Routes() http.Handler {
	router := http.NewServeMux()
	router.HandleFunc("POST /bucket", handler.withCaller(handler.createBucket))
	router.HandleFunc("GET /bucket", handler.withCaller(handler.listBuckets))
	router.HandleFunc("DELETE /bucket/{bucket}", handler.withCaller(handler.deleteBucket))
	router.HandleFunc("POST /object/{bucket}/{name...}", handler.withCaller(handler.upload))
	router.HandleFunc("GET /object/{bucket}/{name...}", handler.withCaller(handler.download))
	router.HandleFunc("DELETE /object/{bucket}/{name...}", handler.withCaller(handler.remove))
	router.HandleFunc("GET /list/{bucket}", handler.withCaller(handler.list))
	// No identity needed: the gateway lets these through without an API key.
	router.HandleFunc("GET /public/{bucket}/{name...}", handler.downloadPublic)
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if _, pattern := router.Handler(request); pattern != "" {
			router.ServeHTTP(writer, request)
			return
		}
		writeUnmatched(writer, request, router)
	})
}

type callerHandler func(writer http.ResponseWriter, request *http.Request, caller Caller)

func (handler *Handler) withCaller(next callerHandler) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		caller, identified := callerFrom(request)
		if !identified {
			writeError(writer, http.StatusUnauthorized, errorResponse{Error: "missing_identity", Message: "requests must come through the gateway"})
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
	if !decodeBody(writer, request, &body) {
		return
	}
	bucket, err := handler.service.CreateBucket(request.Context(), caller, Bucket{ID: body.ID, Public: body.Public})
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
	if errors.Is(err, ErrAlreadyExists) {
		writeError(writer, http.StatusConflict, errorResponse{
			Error: "already_exists", Reason: "object_exists", Parameter: UpsertHeader, Expected: []string{"true"},
			Message: fmt.Sprintf("object %q already exists in bucket %q: send %s: true to replace it",
				request.PathValue("name"), request.PathValue("bucket"), UpsertHeader),
		})
		return
	}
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
			writeError(writer, http.StatusBadRequest, errorResponse{
				Error: "invalid_input", Reason: "invalid_integer", Message: fmt.Sprintf("%s %q is not an integer", name, value), Parameter: name,
			})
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

// errorResponse is the error format of decision 0016: error and message always, the other
// fields when they apply.
type errorResponse struct {
	Error      string   `json:"error"`
	Reason     string   `json:"reason,omitempty"`
	Message    string   `json:"message"`
	Code       string   `json:"code,omitempty"`
	Hint       string   `json:"hint,omitempty"`
	Table      string   `json:"table,omitempty"`
	Column     string   `json:"column,omitempty"`
	Constraint string   `json:"constraint,omitempty"`
	Parameter  string   `json:"parameter,omitempty"`
	Position   int      `json:"position,omitempty"`
	Expected   []string `json:"expected,omitempty"`
}

// Names of Postgres conditions storage reports, by SQLSTATE.
var conditionNames = map[string]string{
	"42501": "insufficient_privilege",
	"23514": "check_violation",
}

func (handler *Handler) writeFailure(writer http.ResponseWriter, request *http.Request, err error) {
	bucket, name := request.PathValue("bucket"), request.PathValue("name")
	var tooLarge *http.MaxBytesError
	var inputError *InputError
	var databaseError *DatabaseError
	switch {
	case errors.Is(err, ErrFileTooLarge), errors.As(err, &tooLarge):
		writeError(writer, http.StatusRequestEntityTooLarge, errorResponse{
			Error: "file_too_large", Message: "the file is larger than " + strconv.FormatInt(handler.maxFileSize, 10) + " bytes",
		})
	case errors.As(err, &inputError):
		writeError(writer, http.StatusBadRequest, errorResponse{
			Error: "invalid_input", Reason: inputError.Reason, Message: inputError.Message, Parameter: inputError.Parameter,
		})
	case errors.As(err, &databaseError):
		status, code := http.StatusBadRequest, "invalid_input"
		if errors.Is(err, ErrPermissionDenied) {
			status, code = http.StatusForbidden, "permission_denied"
		}
		writeError(writer, status, errorResponse{
			Error: code, Reason: conditionNames[databaseError.Code], Message: databaseError.Message, Code: databaseError.Code,
			Hint: databaseError.Hint, Table: databaseError.Table, Column: databaseError.Column, Constraint: databaseError.Constraint,
		})
	case errors.Is(err, ErrNotFound):
		writeError(writer, http.StatusNotFound, errorResponse{
			Error: "not_found", Message: fmt.Sprintf("object %q not found in bucket %q", name, bucket),
		})
	case errors.Is(err, ErrBucketNotFound):
		writeError(writer, http.StatusNotFound, errorResponse{
			Error: "bucket_not_found", Message: fmt.Sprintf("bucket %q not found", bucket), Parameter: "bucket",
		})
	case errors.Is(err, ErrBucketNotEmpty):
		writeError(writer, http.StatusConflict, errorResponse{
			Error: "bucket_not_empty", Message: fmt.Sprintf("bucket %q still has objects: delete them first", bucket),
		})
	case errors.Is(err, ErrPermissionDenied):
		writeError(writer, http.StatusForbidden, errorResponse{Error: "permission_denied", Message: err.Error()})
	default:
		handler.logger.ErrorContext(request.Context(), "request failed", "method", request.Method, "path", request.URL.Path, "error", err)
		writeError(writer, http.StatusInternalServerError, errorResponse{Error: "internal_error", Message: "internal error"})
	}
}

// decodeBody reads a JSON body into target, or answers why it cannot.
func decodeBody(writer http.ResponseWriter, request *http.Request, target any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, maximumJSONBodyBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(writer, http.StatusRequestEntityTooLarge, errorResponse{
			Error: "invalid_input", Reason: "body_too_large", Message: "request body must not exceed 64 KiB", Parameter: "body",
		})
		return false
	}
	if err != nil {
		writeError(writer, http.StatusBadRequest, errorResponse{Error: "invalid_input", Message: "request body could not be read"})
		return false
	}

	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeError(writer, http.StatusBadRequest, bodyError(body, target, err))
		return false
	}
	return true
}

func bodyError(body []byte, target any, err error) errorResponse {
	invalidJSON := errorResponse{Error: "invalid_input", Reason: "invalid_json", Message: "request body must be a JSON object", Parameter: "body"}
	var syntaxError *json.SyntaxError
	var typeError *json.UnmarshalTypeError
	switch {
	case errors.As(err, &syntaxError):
		if syntaxError.Offset > 0 && int(syntaxError.Offset) <= len(body) {
			invalidJSON.Position = utf8.RuneCount(body[:syntaxError.Offset])
		}
		return invalidJSON
	case errors.As(err, &typeError) && typeError.Field != "":
		return errorResponse{
			Error: "invalid_input", Reason: "invalid_field_type", Parameter: typeError.Field,
			Message: fmt.Sprintf("field %q must be %s", typeError.Field, describeType(typeError.Type)),
		}
	}
	// encoding/json has no typed error for an unknown field, only this stable message.
	if quoted, found := strings.CutPrefix(err.Error(), "json: unknown field "); found {
		name, unquoteErr := strconv.Unquote(quoted)
		if unquoteErr == nil {
			return errorResponse{
				Error: "invalid_input", Reason: "unknown_field", Message: fmt.Sprintf("unknown field %q", name), Parameter: name, Expected: jsonFields(target),
			}
		}
	}
	// An empty body, an array or a string: not an object at all.
	return invalidJSON
}

// jsonFields lists the JSON names of the fields of the struct target points to, in order.
func jsonFields(target any) []string {
	targetType := reflect.TypeOf(target)
	for targetType.Kind() == reflect.Pointer {
		targetType = targetType.Elem()
	}
	var names []string
	for field := range targetType.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name != "" && name != "-" {
			names = append(names, name)
		}
	}
	return names
}

// describeType names a JSON type the way a client sees it.
func describeType(goType reflect.Type) string {
	switch goType.Kind() {
	case reflect.Bool:
		return "a boolean"
	case reflect.String:
		return "a string"
	default:
		return "a " + goType.String()
	}
}

// writeUnmatched lets the router decide between 404 and 405, and which methods to put in
// Allow, then answers in JSON.
func writeUnmatched(writer http.ResponseWriter, request *http.Request, router *http.ServeMux) {
	outcome := &statusRecorder{header: http.Header{}}
	router.ServeHTTP(outcome, request)
	switch outcome.status {
	case http.StatusNotFound:
		writeError(writer, http.StatusNotFound, errorResponse{
			Error: "not_found", Reason: "unknown_route", Message: "no route " + request.Method + " " + request.URL.Path,
		})
	case http.StatusMethodNotAllowed:
		allow := outcome.header.Get("Allow")
		writer.Header().Set("Allow", allow)
		writeError(writer, http.StatusMethodNotAllowed, errorResponse{
			Error: "method_not_allowed", Message: request.Method + " is not accepted on " + request.URL.Path, Expected: strings.Split(allow, ", "),
		})
	default:
		// Redirects to the clean form of a path: nothing to translate.
		router.ServeHTTP(writer, request)
	}
}

// statusRecorder keeps the status and headers a handler writes, and drops its body.
type statusRecorder struct {
	header http.Header
	status int
}

func (recorder *statusRecorder) Header() http.Header { return recorder.header }

func (recorder *statusRecorder) WriteHeader(status int) { recorder.status = status }

func (recorder *statusRecorder) Write(body []byte) (int, error) {
	if recorder.status == 0 {
		recorder.status = http.StatusOK
	}
	return len(body), nil
}

func writeError(writer http.ResponseWriter, status int, response errorResponse) {
	writeJSON(writer, status, response)
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.WriteHeader(status)
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		slog.Warn("response not written", "error", err)
	}
}
