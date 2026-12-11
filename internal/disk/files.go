// Package disk keeps file contents in one directory, each under the opaque identifier the
// objects service gives it. Names chosen by clients never reach the file system.
package disk

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// temporaryPrefix starts the name of a file being uploaded, before it is renamed into place.
const temporaryPrefix = ".upload-"

// fileIDPattern accepts the lowercase UUIDs the service generates and nothing that could
// leave the directory.
var fileIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ErrInvalidFileID reports an identifier that is not one the service generates.
var ErrInvalidFileID = errors.New("invalid file ID")

// Files stores contents under a root directory.
type Files struct {
	root string
}

// New returns a store in root, creating the directory if needed.
func New(root string) (*Files, error) {
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, fmt.Errorf("create storage directory: %w", err)
	}
	return &Files{root: root}, nil
}

// Write copies content to a temporary file, then renames it into place, so a reader never sees
// a partly written file and a failed upload leaves nothing behind.
func (files *Files) Write(fileID string, content io.Reader) (int64, error) {
	target, err := files.path(fileID)
	if err != nil {
		return 0, err
	}
	temporary, err := os.CreateTemp(files.root, temporaryPrefix+"*")
	if err != nil {
		return 0, fmt.Errorf("create temporary file: %w", err)
	}

	size, err := io.Copy(temporary, content)
	if err == nil {
		err = temporary.Sync()
	}
	err = errors.Join(err, temporary.Close())
	if err == nil {
		err = os.Rename(temporary.Name(), target)
	}
	if err != nil {
		// The copy error stays reachable with errors.As, for example *http.MaxBytesError.
		return 0, errors.Join(fmt.Errorf("store contents: %w", err), os.Remove(temporary.Name()))
	}
	return size, nil
}

// Open opens the contents of fileID for reading.
func (files *Files) Open(fileID string) (io.ReadSeekCloser, error) {
	target, err := files.path(fileID)
	if err != nil {
		return nil, err
	}
	return os.Open(target) //nolint:gosec // target is root joined with a checked UUID.
}

// Remove deletes the contents of fileID.
func (files *Files) Remove(fileID string) error {
	target, err := files.path(fileID)
	if err != nil {
		return err
	}
	return os.Remove(target)
}

// FileIDs returns the identifiers of the contents last written before before. Contents written
// since may belong to an upload whose row is not recorded yet.
func (files *Files) FileIDs(before time.Time) ([]string, error) {
	var fileIDs []string
	err := files.walk(before, func(entry fs.DirEntry) error {
		if fileIDPattern.MatchString(entry.Name()) {
			fileIDs = append(fileIDs, entry.Name())
		}
		return nil
	})
	return fileIDs, err
}

// RemoveUnfinished deletes the temporary files of uploads last written before before: a hard
// stop during an upload leaves its temporary file behind. It returns how many it deleted.
func (files *Files) RemoveUnfinished(before time.Time) (int, error) {
	removed := 0
	err := files.walk(before, func(entry fs.DirEntry) error {
		if !strings.HasPrefix(entry.Name(), temporaryPrefix) {
			return nil
		}
		err := os.Remove(filepath.Join(files.root, entry.Name()))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil {
			removed++
		}
		return err
	})
	return removed, err
}

// walk calls visit for each regular file of the root last written before before.
func (files *Files) walk(before time.Time, visit func(fs.DirEntry) error) error {
	entries, err := os.ReadDir(files.root)
	if err != nil {
		return fmt.Errorf("read storage directory: %w", err)
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue // Removed since the directory was read.
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", entry.Name(), err)
		}
		if !info.ModTime().Before(before) {
			continue
		}
		if err := visit(entry); err != nil {
			return err
		}
	}
	return nil
}

func (files *Files) path(fileID string) (string, error) {
	if !fileIDPattern.MatchString(fileID) {
		return "", fmt.Errorf("%w: %q", ErrInvalidFileID, fileID)
	}
	return filepath.Join(files.root, fileID), nil
}

// NewFileID returns a random version 4 UUID, the form Write, Open and Remove accept.
func NewFileID() string {
	var bytes [16]byte
	// crypto/rand.Read never returns an error: it crashes the program instead.
	_, _ = rand.Read(bytes[:])
	bytes[6] = bytes[6]&0x0f | 0x40 // version 4
	bytes[8] = bytes[8]&0x3f | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[0:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:16])
}
