package objects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
)

type transferRequest struct {
	Bucket string `json:"bucket"`
	From   string `json:"from"`
	To     string `json:"to"`
	// ToBucket is the destination bucket, Bucket when left out.
	ToBucket string `json:"to_bucket"`
}

type namesRequest struct {
	Names []string `json:"names"`
}

func (handler *Handler) upload(writer http.ResponseWriter, request *http.Request, caller Caller) {
	if request.ContentLength > handler.maxFileSize {
		handler.writeFailure(writer, request, ErrFileTooLarge)
		return
	}
	upload := handler.uploadRequest(writer, request)
	upload.Replace = request.Header.Get(UpsertHeader) == "true"
	object, created, err := handler.service.Upload(request.Context(), caller, upload)
	handler.writeUploaded(writer, request, object, created, err)
}

// uploadRequest reads the file and its description from the request.
func (handler *Handler) uploadRequest(writer http.ResponseWriter, request *http.Request) UploadRequest {
	return UploadRequest{
		Location:     pathLocation(request),
		ContentType:  request.Header.Get("Content-Type"),
		CacheControl: request.Header.Get("Cache-Control"),
		UserMetadata: request.Header.Get(MetadataHeader),
		Content:      http.MaxBytesReader(writer, request.Body, handler.maxFileSize),
	}
}

func (handler *Handler) writeUploaded(writer http.ResponseWriter, request *http.Request, object Object, created bool, err error) {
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
	object, file, err := handler.service.Download(request.Context(), caller, pathLocation(request))
	handler.serveFile(writer, request, object, file, err, privateCacheControl)
}

func (handler *Handler) downloadPublic(writer http.ResponseWriter, request *http.Request) {
	object, file, err := handler.service.DownloadPublic(request.Context(), pathLocation(request))
	handler.serveFile(writer, request, object, file, err, object.CacheControl)
}

func (handler *Handler) info(writer http.ResponseWriter, request *http.Request, caller Caller) {
	object, err := handler.service.Info(request.Context(), caller, pathLocation(request))
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, object)
}

func (handler *Handler) remove(writer http.ResponseWriter, request *http.Request, caller Caller) {
	object, err := handler.service.Delete(request.Context(), caller, pathLocation(request))
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, object)
}

func (handler *Handler) removeMany(writer http.ResponseWriter, request *http.Request, caller Caller) {
	var body namesRequest
	if !bodyDecoder.Decode(writer, request, &body) {
		return
	}
	deleted, err := handler.service.DeleteMany(request.Context(), caller, request.PathValue("bucket"), body.Names)
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	if deleted == nil {
		deleted = []Object{} // an empty JSON array, not null
	}
	writeJSON(writer, http.StatusOK, deleted)
}

func (handler *Handler) move(writer http.ResponseWriter, request *http.Request, caller Caller) {
	handler.transfer(writer, request, caller, http.StatusOK, handler.service.Move)
}

func (handler *Handler) copy(writer http.ResponseWriter, request *http.Request, caller Caller) {
	handler.transfer(writer, request, caller, http.StatusCreated, handler.service.Copy)
}

type transferFunction func(ctx context.Context, caller Caller, from, to Location) (Object, error)

func (handler *Handler) transfer(writer http.ResponseWriter, request *http.Request, caller Caller, status int, perform transferFunction) {
	var body transferRequest
	if !bodyDecoder.Decode(writer, request, &body) {
		return
	}
	toBucket := body.ToBucket
	if toBucket == "" {
		toBucket = body.Bucket
	}
	to := Location{Bucket: toBucket, Name: body.To}
	object, err := perform(request.Context(), caller, Location{Bucket: body.Bucket, Name: body.From}, to)
	if errors.Is(err, ErrAlreadyExists) {
		writeError(writer, http.StatusConflict, errorResponse{
			Error: "already_exists", Reason: "object_exists", Parameter: "to",
			Message: fmt.Sprintf("object %q already exists in bucket %q", to.Name, to.Bucket),
		})
		return
	}
	if errors.Is(err, ErrNotFound) {
		writeError(writer, http.StatusNotFound, errorResponse{
			Error: "not_found", Parameter: "from", Message: fmt.Sprintf("object %q not found in bucket %q", body.From, body.Bucket),
		})
		return
	}
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, status, object)
}

// pageParameters are those that ask for a page: the answer is then an object, not an array.
var pageParameters = []string{"search", "sort", "order", "after"}

func (handler *Handler) list(writer http.ResponseWriter, request *http.Request, caller Caller) {
	parameters := request.URL.Query()
	paged := slices.ContainsFunc(pageParameters, parameters.Has)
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
	if paged {
		handler.page(writer, request, caller, options)
		return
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

func (handler *Handler) page(writer http.ResponseWriter, request *http.Request, caller Caller, options ListOptions) {
	parameters := request.URL.Query()
	if parameters.Has("offset") {
		handler.writeFailure(writer, request, &InputError{
			Reason: ReasonUnexpectedParameter, Parameter: "offset", Message: "offset does not go with search, sort, order or after: continue with next_after",
		})
		return
	}
	page, err := handler.service.Page(request.Context(), caller, request.PathValue("bucket"), PageRequest{
		Prefix: options.Prefix, Search: parameters.Get("search"), Sort: parameters.Get("sort"), Order: parameters.Get("order"),
		Limit: options.Limit, After: parameters.Get("after"),
	})
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	if page.Objects == nil {
		page.Objects = []Object{} // an empty JSON array, not null
	}
	writeJSON(writer, http.StatusOK, page)
}
