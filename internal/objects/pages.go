package objects

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// SortField is what a page of objects is sorted by.
type SortField string

// Fields a page can be sorted by, named as in the description of a file.
const (
	SortByName      SortField = "name"
	SortBySize      SortField = "size"
	SortByCreatedAt SortField = "created_at"
	SortByUpdatedAt SortField = "updated_at"
)

const (
	ascending  = "asc"
	descending = "desc"
	// maximumSearchBytes is that of a name: a longer text is in none.
	maximumSearchBytes = maximumObjectNameBytes
)

var (
	sortFields = []string{string(SortByName), string(SortBySize), string(SortByCreatedAt), string(SortByUpdatedAt)}
	sortOrders = []string{ascending, descending}
)

// PageRequest asks for a page of objects, as the client wrote it.
type PageRequest struct {
	// Prefix keeps the objects whose name starts with it, such as "avatars/".
	Prefix string
	// Search keeps the objects whose name holds it after the prefix, whatever the case.
	Search string
	// Sort and Order are "name" and "asc" when empty.
	Sort  string
	Order string
	Limit int
	// After is the NextAfter of the previous page, empty for the first one.
	After string
}

// Page is a page of objects.
type Page struct {
	Objects []Object `json:"objects"`
	// NextAfter asks for the next page, nil on the last one.
	NextAfter *string `json:"next_after"`
}

// SearchOptions selects sorted objects, once checked.
type SearchOptions struct {
	Prefix string
	Search string
	Sort   SortField
	// Descending reverses the order, names that decide between equal values included.
	Descending bool
	Limit      int
	// After is the position to continue after, or nil to start.
	After *Position
}

// Position is the place of an object in a sorted list. It stays valid when the object is
// deleted or hidden since.
type Position struct {
	// Value is the object's sort value as text, empty when sorting by name.
	Value string
	Name  string
}

// cursor is a Position as the client keeps it. It is not signed: whatever it holds, the caller's
// rights decide what the page shows.
type cursor struct {
	// List identifies the list the position belongs to.
	List  string `json:"l"`
	Value string `json:"v,omitempty"`
	Name  string `json:"n"`
}

// Page returns a page of the objects of bucket the caller can see, searched and sorted.
func (service *Service) Page(ctx context.Context, caller Caller, bucket string, request PageRequest) (Page, error) {
	options, err := checkPageRequest(bucket, request)
	if err != nil {
		return Page{}, err
	}
	list := listID(bucket, options)
	if request.After != "" {
		options.After, err = readCursor(request.After, list, options.Sort)
		if err != nil {
			return Page{}, err
		}
	}
	// One more than asked tells whether there is a next page.
	options.Limit++
	found, err := service.metadata.SearchObjects(ctx, caller, bucket, options)
	if err != nil {
		return Page{}, err
	}
	if len(found) <= request.Limit {
		return Page{Objects: found}, nil
	}
	found = found[:request.Limit]
	next, err := writeCursor(list, found[len(found)-1], options.Sort)
	if err != nil {
		return Page{}, err
	}
	return Page{Objects: found, NextAfter: &next}, nil
}

func checkPageRequest(bucket string, request PageRequest) (SearchOptions, error) {
	if err := CheckBucketID(bucket); err != nil {
		return SearchOptions{}, err
	}
	if err := checkListLimit(request.Limit); err != nil {
		return SearchOptions{}, err
	}
	for _, text := range []struct{ parameter, value string }{{"prefix", request.Prefix}, {"search", request.Search}} {
		if len(text.value) > maximumSearchBytes || !utf8.ValidString(text.value) || strings.ContainsRune(text.value, 0) {
			return SearchOptions{}, &InputError{
				Reason: ReasonInvalidText, Parameter: text.parameter,
				Message: fmt.Sprintf("%s must be valid UTF-8 of at most %d bytes, without a null character", text.parameter, maximumSearchBytes),
			}
		}
	}
	sort, order := request.Sort, request.Order
	if sort == "" {
		sort = string(SortByName)
	}
	if order == "" {
		order = ascending
	}
	if !slices.Contains(sortFields, sort) {
		return SearchOptions{}, &InputError{Reason: ReasonUnknownSortField, Parameter: "sort", Message: fmt.Sprintf("files cannot be sorted by %q", sort), Expected: sortFields}
	}
	if !slices.Contains(sortOrders, order) {
		return SearchOptions{}, &InputError{Reason: ReasonUnknownSortOrder, Parameter: "order", Message: fmt.Sprintf("unknown sort order %q", order), Expected: sortOrders}
	}
	return SearchOptions{
		Prefix: request.Prefix, Search: request.Search, Sort: SortField(sort), Descending: order == descending, Limit: request.Limit,
	}, nil
}

func checkListLimit(limit int) error {
	if limit <= 0 || limit > maximumListLimit {
		return &InputError{Reason: ReasonOutOfRange, Parameter: "limit", Message: fmt.Sprintf("limit must be between 1 and %d", maximumListLimit)}
	}
	return nil
}

// listID is the same for the pages of one list: same bucket, prefix, search and order. The
// limit may change from one page to the next.
func listID(bucket string, options SearchOptions) string {
	digest := sha256.Sum256(fmt.Appendf(nil, "%q %q %q %q %t", bucket, options.Prefix, options.Search, options.Sort, options.Descending))
	return base64.RawURLEncoding.EncodeToString(digest[:12])
}

func writeCursor(list string, last Object, sort SortField) (string, error) {
	encoded, err := json.Marshal(cursor{List: list, Value: sortValue(last, sort), Name: last.Name})
	if err != nil {
		return "", fmt.Errorf("write cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(encoded), nil
}

func readCursor(text, list string, sort SortField) (*Position, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return nil, invalidCursor("after must be the next_after of the previous page")
	}
	var read cursor
	if json.Unmarshal(decoded, &read) != nil || CheckObjectName(read.Name) != nil || !isSortValue(read.Value, sort) {
		return nil, invalidCursor("after must be the next_after of the previous page")
	}
	if read.List != list {
		return nil, invalidCursor("after comes from another list: start again without it when the bucket, prefix, search, sort or order changes")
	}
	return &Position{Value: read.Value, Name: read.Name}, nil
}

func invalidCursor(message string) error {
	return &InputError{Reason: ReasonInvalidCursor, Parameter: "after", Message: message}
}

func sortValue(object Object, sort SortField) string {
	switch sort {
	case SortBySize:
		return strconv.FormatInt(object.Size, 10)
	case SortByCreatedAt:
		return object.CreatedAt.UTC().Format(time.RFC3339Nano)
	case SortByUpdatedAt:
		return object.UpdatedAt.UTC().Format(time.RFC3339Nano)
	case SortByName:
	}
	return ""
}

// isSortValue reports whether sortValue could have written value.
func isSortValue(value string, sort SortField) bool {
	switch sort {
	case SortBySize:
		size, err := strconv.ParseInt(value, 10, 64)
		return err == nil && size >= 0
	case SortByCreatedAt, SortByUpdatedAt:
		date, err := time.Parse(time.RFC3339Nano, value)
		return err == nil && date.Year() > 0
	case SortByName:
	}
	return value == ""
}
