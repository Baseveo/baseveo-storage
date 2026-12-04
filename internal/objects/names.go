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
		return fmt.Errorf("%w: a bucket ID has 1 to 63 lowercase letters, digits, - or _, and starts with a letter or digit", ErrInvalidInput)
	}
	return nil
}

// CheckObjectName reports why name cannot name an object, or nil. Names are paths such as
// "avatars/alice.png": the segments must not be empty, "." or "..", so a name always means one
// place and policies that compare prefixes cannot be fooled.
func CheckObjectName(name string) error {
	if name == "" || len(name) > maximumObjectNameBytes {
		return fmt.Errorf("%w: an object name has 1 to %d bytes", ErrInvalidInput, maximumObjectNameBytes)
	}
	if !utf8.ValidString(name) {
		return fmt.Errorf("%w: an object name must be valid UTF-8", ErrInvalidInput)
	}
	if strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return fmt.Errorf("%w: an object name must not contain control characters", ErrInvalidInput)
	}
	for segment := range strings.SplitSeq(name, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return fmt.Errorf("%w: %q has an empty, . or .. segment", ErrInvalidInput, name)
		}
	}
	return nil
}

// NormalizeContentType returns the media type to store for an upload, defaulting to binary.
func NormalizeContentType(value string) (string, error) {
	if value == "" {
		return defaultContentType, nil
	}
	if len(value) > maximumContentTypeLength {
		return "", fmt.Errorf("%w: content type longer than %d characters", ErrInvalidInput, maximumContentTypeLength)
	}
	mediaType, parameters, err := mime.ParseMediaType(value)
	if err != nil {
		return "", fmt.Errorf("%w: content type %q: %w", ErrInvalidInput, value, err)
	}
	return mime.FormatMediaType(mediaType, parameters), nil
}
