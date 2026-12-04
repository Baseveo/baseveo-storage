package objects_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

func TestObjectNamesThatAreAccepted(t *testing.T) {
	tests := []string{"me.png", "alice/avatars/me.png", "rapport final (v2).pdf", "été/photo.jpg", strings.Repeat("a", 1024)}

	for _, name := range tests {
		t.Run(name, func(t *testing.T) {
			err := objects.CheckObjectName(name)

			assert.NoError(t, err)
		})
	}
}

func TestObjectNamesThatAreRefused(t *testing.T) {
	tests := []struct {
		name   string
		object string
	}{
		{name: "empty", object: ""},
		{name: "too long", object: strings.Repeat("a", 1025)},
		{name: "parent segment", object: "alice/../bob/me.png"},
		{name: "current segment", object: "./me.png"},
		{name: "trailing slash", object: "alice/"},
		{name: "null byte", object: "me\x00.png"},
		{name: "invalid UTF-8", object: "me\xff.png"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := objects.CheckObjectName(test.object)

			assert.ErrorIs(t, err, objects.ErrInvalidInput)
		})
	}
}

func TestBucketIDs(t *testing.T) {
	tests := []struct {
		id       string
		accepted bool
	}{
		{id: "avatars", accepted: true},
		{id: "user-files_2", accepted: true},
		{id: "", accepted: false},
		{id: "Avatars", accepted: false},
		{id: "-avatars", accepted: false},
		{id: "a/b", accepted: false},
		{id: strings.Repeat("a", 64), accepted: false},
	}

	for _, test := range tests {
		t.Run(test.id, func(t *testing.T) {
			err := objects.CheckBucketID(test.id)

			assert.Equal(t, test.accepted, err == nil, err)
		})
	}
}

func TestContentTypesAreNormalized(t *testing.T) {
	contentType, err := objects.NormalizeContentType("Text/HTML; Charset=UTF-8")

	require.NoError(t, err)
	assert.Equal(t, "text/html; charset=UTF-8", contentType)
}
