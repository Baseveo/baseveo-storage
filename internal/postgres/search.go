package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

// sortTypes gives the type of each column a list can be sorted by, name excepted.
var sortTypes = map[objects.SortField]string{
	objects.SortBySize:      "bigint",
	objects.SortByCreatedAt: "timestamptz",
	objects.SortByUpdatedAt: "timestamptz",
}

// SearchObjects lists the descriptions the caller may see in bucket, as options select and sort
// them.
func (metadata *Metadata) SearchObjects(ctx context.Context, caller objects.Caller, bucket string, options objects.SearchOptions) ([]objects.Object, error) {
	statement, arguments := searchStatement(bucket, options)
	var found []objects.Object
	err := metadata.asCaller(ctx, caller, func(transaction pgx.Tx) error {
		rows, err := transaction.Query(ctx, statement, arguments...)
		if err != nil {
			return err
		}
		found, err = pgx.CollectRows(rows, scanObject)
		return err
	})
	return found, translate(err, nil)
}

// searchStatement writes the query of a page. Only fixed names go in the SQL: what the client
// wrote is in the parameters.
//
// No index serves the sizes and dates: over a million files, sorting takes up to 0.5 s, while
// Postgres would follow such an index file by file to find a rare text, ten times slower.
func searchStatement(bucket string, options objects.SearchOptions) (string, []any) {
	var values parameters
	conditions := []string{"bucket_id = " + values.add(bucket)}
	rest := "name"
	if options.Prefix != "" {
		prefix := values.add(options.Prefix) + "::text"
		// starts_with, not LIKE: a prefix holding % or _ must match literally.
		conditions = append(conditions, "starts_with(name, "+prefix+")")
		rest = "substr(name, length(" + prefix + ") + 1)"
	}
	if options.Search != "" {
		conditions = append(conditions, holds(rest, values.add(options.Search)+"::text", options.Search))
	}

	direction, comparison := "ASC", ">"
	if options.Descending {
		direction, comparison = "DESC", "<"
	}
	order := "name " + direction
	columnType, sortsByValue := sortTypes[options.Sort]
	if sortsByValue {
		order = fmt.Sprintf("%s %s, %s", options.Sort, direction, order)
	}
	if after := options.After; after != nil {
		if sortsByValue {
			conditions = append(conditions, fmt.Sprintf("(%s, name) %s (%s::text::%s, %s::text)",
				options.Sort, comparison, values.add(after.Value), columnType, values.add(after.Name)))
		} else {
			conditions = append(conditions, fmt.Sprintf("name %s %s::text", comparison, values.add(after.Name)))
		}
	}
	statement := "SELECT " + objectColumns + " FROM storage.objects WHERE " + strings.Join(conditions, " AND ") +
		" ORDER BY " + order + " LIMIT " + values.add(options.Limit)
	return statement, values
}

// parameters collects the values of a statement while its SQL is written.
//
// It is a type with a method on purpose: written as a closure over a local slice, Go 1.27.5
// optimized the slice away, and Postgres received NULL for both values of a plain list.
type parameters []any

// add keeps value and returns its place in the SQL.
func (values *parameters) add(value any) string {
	*values = append(*values, value)
	return fmt.Sprintf("$%d", len(*values))
}

// holds writes the condition that text holds the parameter search, whatever the case. The
// collation makes case the same for every language and database. An accented letter is one
// character or a letter and its accent, as on macOS: both forms of search are looked for, as
// normalizing every name would be five times slower.
func holds(text, parameter, search string) string {
	const fold = "casefold(%s COLLATE pg_catalog.pg_unicode_fast)"
	folded := fmt.Sprintf(fold, text)
	forms := []string{parameter}
	if strings.ContainsFunc(search, func(character rune) bool { return character > 127 }) {
		forms = []string{"normalize(" + parameter + ", NFC)", "normalize(" + parameter + ", NFD)"}
	}
	conditions := make([]string, 0, len(forms))
	for _, form := range forms {
		conditions = append(conditions, fmt.Sprintf("strpos(%s, %s) > 0", folded, fmt.Sprintf(fold, form)))
	}
	return "(" + strings.Join(conditions, " OR ") + ")"
}

func scanObject(row pgx.CollectableRow) (objects.Object, error) {
	var object objects.Object
	err := row.Scan(objectTargets(&object)...)
	return object, err
}
