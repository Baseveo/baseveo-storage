package objects

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

const (
	maximumUserMetadataBytes  = 4096
	maximumCacheControlLength = 255
	defaultCacheControl       = "max-age=3600"
	// MetadataHeader carries the JSON object to attach to an uploaded file.
	MetadataHeader = "X-Metadata"
)

// checkUserMetadata turns an X-Metadata value into the compact JSON object to store.
func checkUserMetadata(value string) (json.RawMessage, error) {
	if value == "" {
		return emptyMetadata, nil
	}
	if len(value) > maximumUserMetadataBytes {
		return nil, &InputError{
			Reason: ReasonMetadataTooLarge, Parameter: MetadataHeader,
			Message: fmt.Sprintf("%s takes %d bytes, over the limit of %d", MetadataHeader, len(value), maximumUserMetadataBytes),
		}
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(value), &object); err != nil || object == nil {
		return nil, &InputError{Reason: ReasonInvalidMetadata, Parameter: MetadataHeader, Message: MetadataHeader + " must be a JSON object"}
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(value)); err != nil {
		return nil, &InputError{Reason: ReasonInvalidMetadata, Parameter: MetadataHeader, Message: MetadataHeader + " must be a JSON object"}
	}
	return compact.Bytes(), nil
}

// checkCacheControl returns the Cache-Control value to serve the file with.
func checkCacheControl(value string) (string, error) {
	if value == "" {
		return defaultCacheControl, nil
	}
	if len(value) > maximumCacheControlLength || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return "", &InputError{
			Reason: ReasonInvalidCacheControl, Parameter: "Cache-Control",
			Message: fmt.Sprintf("Cache-Control must be at most %d characters, without control characters", maximumCacheControlLength),
		}
	}
	return value, nil
}
