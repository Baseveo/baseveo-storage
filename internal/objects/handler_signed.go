package objects

import (
	"net/http"
	"time"
)

type signRequest struct {
	ExpiresIn int64 `json:"expires_in"`
}

type signManyRequest struct {
	Names     []string `json:"names"`
	ExpiresIn int64    `json:"expires_in"`
}

type signUploadRequest struct {
	Upsert bool `json:"upsert"`
}

func (handler *Handler) signURL(writer http.ResponseWriter, request *http.Request, caller Caller) {
	var body signRequest
	if !bodyDecoder.Decode(writer, request, &body) {
		return
	}
	signedURL, err := handler.service.SignURL(request.Context(), caller, pathLocation(request), seconds(body.ExpiresIn))
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]string{"signed_url": signedURL})
}

func (handler *Handler) signURLs(writer http.ResponseWriter, request *http.Request, caller Caller) {
	var body signManyRequest
	if !bodyDecoder.Decode(writer, request, &body) {
		return
	}
	signed, err := handler.service.SignURLs(request.Context(), caller, request.PathValue("bucket"), body.Names, seconds(body.ExpiresIn))
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, signed)
}

func (handler *Handler) downloadSigned(writer http.ResponseWriter, request *http.Request) {
	object, file, err := handler.service.DownloadSigned(request.Context(), pathLocation(request), request.URL.Query().Get("token"))
	handler.serveFile(writer, request, object, file, err, privateCacheControl)
}

func (handler *Handler) signUpload(writer http.ResponseWriter, request *http.Request, caller Caller) {
	var body signUploadRequest
	// The body is optional: without one, the upload does not replace an existing file.
	if request.ContentLength != 0 && !bodyDecoder.Decode(writer, request, &body) {
		return
	}
	signed, err := handler.service.SignUpload(request.Context(), caller, pathLocation(request), body.Upsert)
	if err != nil {
		handler.writeFailure(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, signed)
}

func (handler *Handler) uploadSigned(writer http.ResponseWriter, request *http.Request) {
	if request.ContentLength > handler.maxFileSize {
		handler.writeFailure(writer, request, ErrFileTooLarge)
		return
	}
	object, created, err := handler.service.UploadSigned(request.Context(), request.URL.Query().Get("token"), handler.uploadRequest(writer, request))
	handler.writeUploaded(writer, request, object, created, err)
}

// seconds turns a number of seconds from a request into a duration, saturating rather than
// overflowing so that a huge value is refused as out of range.
func seconds(value int64) time.Duration {
	if value > int64(maximumSignedURLLifetime/time.Second) {
		return maximumSignedURLLifetime + time.Second
	}
	return time.Duration(value) * time.Second
}
