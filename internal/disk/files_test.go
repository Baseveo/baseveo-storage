package disk_test

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/baseveo/baseveo-storage/internal/disk"
)

func TestNewFileIDGivesVersionFourUUIDs(t *testing.T) {
	uuidV4 := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

	fileID := disk.NewFileID()

	assert.Regexp(t, uuidV4, fileID)
}

func TestNewFileIDNeverRepeats(t *testing.T) {
	first, second := disk.NewFileID(), disk.NewFileID()

	assert.NotEqual(t, first, second)
}
