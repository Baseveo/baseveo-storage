package objects

import (
	"fmt"
	"mime"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maximumObjectNameBytes   = 1024
	maximumContentTypeLength = 255
	defaultContentType       = "application/octet-stream"
)

// bucketIDPattern keeps bucket IDs usable as they are in URLs and file paths.
var bucketIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// CheckBucketID reports why id cannot name a bucket, or nil.
func CheckBucketID(id string) error {
	if !bucketIDPattern.MatchString(id) {
		return &InputError{
			Reason: ReasonInvalidBucketID, Parameter: "bucket",
			Message: fmt.Sprintf("bucket ID %q: a bucket ID has 1 to 63 lowercase letters, digits, - or _, and starts with a letter or digit", id),
		}
	}
	return nil
}

// CheckObjectName reports why name cannot name an object, or nil. Names are paths such as
// "avatars/alice.png": the segments must not be empty, "." or "..", so a name always means one
// place and policies that compare prefixes cannot be fooled.
func CheckObjectName(name string) error {
	// The name is quoted only once known to be short and valid UTF-8.
	if name == "" || len(name) > maximumObjectNameBytes {
		return invalidObjectName(fmt.Sprintf("an object name has 1 to %d bytes", maximumObjectNameBytes))
	}
	if !utf8.ValidString(name) {
		return invalidObjectName("an object name must be valid UTF-8")
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return invalidObjectName("an object name must not contain control characters")
	}
	for segment := range strings.SplitSeq(name, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return invalidObjectName(fmt.Sprintf("object name %q has an empty, . or .. segment", name))
		}
	}
	return nil
}

func invalidObjectName(message string) error {
	return &InputError{Reason: ReasonInvalidObjectName, Parameter: "name", Message: message}
}

func invalidContentType(message string) error {
	return &InputError{Reason: ReasonInvalidContentType, Parameter: "Content-Type", Message: message}
}

// NormalizeContentType returns the media type to store for an upload, defaulting to binary.
func NormalizeContentType(value string) (string, error) {
	if value == "" {
		return defaultContentType, nil
	}
	if len(value) > maximumContentTypeLength {
		return "", invalidContentType(fmt.Sprintf("content type longer than %d characters", maximumContentTypeLength))
	}
	mediaType, parameters, err := mime.ParseMediaType(value)
	if err != nil {
		// mime's own message ("mime: expected token after slash") speaks of its parser, not of
		// the header, so it is replaced rather than passed on.
		return "", invalidContentType(fmt.Sprintf("content type %q is not a media type such as image/png", value))
	}
	return mime.FormatMediaType(mediaType, parameters), nil
}
