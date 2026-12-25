//go:build integration

package postgres_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
	"github.com/baseveo/baseveo-storage/internal/postgres"
)

type listed struct {
	name    string
	owner   string
	size    int64
	created string
	updated string
}

// store writes rows directly, as sizes and dates are otherwise the service's to choose.
func store(t testing.TB, pool *pgxpool.Pool, rows ...listed) {
	t.Helper()
	for _, row := range rows {
		_, err := pool.Exec(t.Context(), `
			INSERT INTO storage.objects (bucket_id, name, owner, file_id, size, content_type, created_at, updated_at)
			VALUES ('avatars', $1, $2, gen_random_uuid(), $3, 'text/plain',
				coalesce(nullif($4, ''), '2026-12-01')::timestamptz, coalesce(nullif($5, ''), '2026-12-01')::timestamptz)`,
			row.name, row.owner, row.size, row.created, row.updated)
		require.NoError(t, err)
	}
}

func pageService(metadata *postgres.Metadata) *objects.Service {
	return objects.NewService(objects.Dependencies{Metadata: metadata})
}

func names(found []objects.Object) []string {
	list := make([]string, 0, len(found))
	for _, object := range found {
		list = append(list, object.Name)
	}
	return list
}

// allPages goes through the whole list, limit files at a time.
func allPages(t *testing.T, service *objects.Service, caller objects.Caller, request objects.PageRequest) []string {
	t.Helper()
	var all []string
	for {
		page, err := service.Page(t.Context(), caller, "avatars", request)
		require.NoError(t, err)
		require.LessOrEqual(t, len(page.Objects), request.Limit)
		all = append(all, names(page.Objects)...)
		if page.NextAfter == nil {
			return all
		}
		require.Len(t, page.Objects, request.Limit)
		request.After = *page.NextAfter
	}
}

func TestSearchFindsALiteralTextWhateverTheCase(t *testing.T) {
	pool, metadata := setUp(t)
	store(t, pool,
		listed{name: "docs/100%_done.txt", owner: aliceID},
		listed{name: "docs/100x-done.txt", owner: aliceID},
		listed{name: "docs/back\\slash", owner: aliceID},
		listed{name: "docs/Été.JPG", owner: aliceID},
		listed{name: "docs/e\u0301te\u0301 mac.jpg", owner: aliceID}, // accents apart, as macOS writes them
		listed{name: "docs/Straße", owner: aliceID},
		listed{name: "docs/ΣΊΣΥΦΟΣ", owner: aliceID},
		listed{name: "docs/photos/chat.png", owner: aliceID},
		listed{name: "docs/日本.txt", owner: aliceID},
		listed{name: "other/done.txt", owner: aliceID},
	)
	service := pageService(metadata)
	tests := []struct {
		name   string
		prefix string
		search string
		want   []string
	}{
		{name: "percent", prefix: "docs/", search: "0%", want: []string{"docs/100%_done.txt"}},
		{name: "underscore", prefix: "docs/", search: "_", want: []string{"docs/100%_done.txt"}},
		{name: "backslash", prefix: "docs/", search: `\`, want: []string{`docs/back\slash`}},
		{name: "dot is no wildcard", prefix: "docs/", search: "d.ne", want: nil},
		{name: "other case", prefix: "docs/", search: "DONE", want: []string{"docs/100%_done.txt", "docs/100x-done.txt"}},
		{name: "accents in both forms", prefix: "docs/", search: "ÉTÉ", want: []string{"docs/Été.JPG", "docs/e\u0301te\u0301 mac.jpg"}},
		{name: "accents typed apart", prefix: "docs/", search: "e\u0301te\u0301", want: []string{"docs/Été.JPG", "docs/e\u0301te\u0301 mac.jpg"}},
		{name: "sharp s", prefix: "docs/", search: "STRASSE", want: []string{"docs/Straße"}},
		{name: "final sigma", prefix: "docs/", search: "σίσυφος", want: []string{"docs/ΣΊΣΥΦΟΣ"}},
		{name: "ideograms", prefix: "docs/", search: "本", want: []string{"docs/日本.txt"}},
		{name: "folder below the prefix", prefix: "docs/", search: "photos", want: []string{"docs/photos/chat.png"}},
		{name: "across a folder", prefix: "docs/", search: "photos/ch", want: []string{"docs/photos/chat.png"}},
		{name: "the prefix is not searched", prefix: "docs/", search: "docs", want: nil},
		{name: "whole bucket", search: "done", want: []string{"docs/100%_done.txt", "docs/100x-done.txt", "other/done.txt"}},
		{name: "empty search", prefix: "other/", want: []string{"other/done.txt"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			page, err := service.Page(t.Context(), alice, "avatars", objects.PageRequest{Prefix: test.prefix, Search: test.search, Limit: 100})

			require.NoError(t, err)
			assert.ElementsMatch(t, test.want, names(page.Objects))
		})
	}
}

func TestPagesAreSortedWithoutRepeatingOrSkippingAnyFile(t *testing.T) {
	pool, metadata := setUp(t)
	// Many equal values, and dates that only differ by a microsecond.
	store(t, pool,
		listed{name: "a", owner: aliceID, size: 10, created: "2026-12-03", updated: "2026-12-05T10:00:00.000001Z"},
		listed{name: "b", owner: aliceID, size: 9, created: "2026-12-03", updated: "2026-12-05T10:00:00.000002Z"},
		listed{name: "c", owner: aliceID, size: 10, created: "2026-12-01", updated: "2026-12-05T10:00:00.000001Z"},
		listed{name: "d", owner: aliceID, size: 100, created: "2026-12-03", updated: "2026-12-05T10:00:00Z"},
		listed{name: "e", owner: aliceID, size: 10, created: "2026-12-02", updated: "2026-12-05T10:00:00.000001Z"},
	)
	service := pageService(metadata)
	tests := []struct {
		sort string
		want []string
	}{
		{sort: "name", want: []string{"a", "b", "c", "d", "e"}},
		{sort: "size", want: []string{"b", "a", "c", "e", "d"}},
		{sort: "created_at", want: []string{"c", "e", "a", "b", "d"}},
		{sort: "updated_at", want: []string{"d", "a", "c", "e", "b"}},
	}
	for _, test := range tests {
		for _, limit := range []int{1, 2, 5} {
			t.Run(fmt.Sprintf("%s by %d", test.sort, limit), func(t *testing.T) {
				assert.Equal(t, test.want, allPages(t, service, alice, objects.PageRequest{Sort: test.sort, Limit: limit}))

				reversed := slices.Clone(test.want)
				slices.Reverse(reversed)
				assert.Equal(t, reversed, allPages(t, service, alice, objects.PageRequest{Sort: test.sort, Order: "desc", Limit: limit}))
			})
		}
	}
}

func TestPagesByNameKeepTheOrderOfTheFormerList(t *testing.T) {
	pool, metadata := setUp(t)
	for _, name := range []string{"B", "a", "é", "Z/1", "z-2", "z 3", "10", "9", "_x"} {
		store(t, pool, listed{name: name, owner: aliceID})
	}
	former, err := metadata.ListObjects(t.Context(), alice, "avatars", objects.ListOptions{Limit: 100})
	require.NoError(t, err)

	assert.Equal(t, names(former), allPages(t, pageService(metadata), alice, objects.PageRequest{Sort: "name", Limit: 2}))
}

func TestHiddenFilesChangeNothingInThePages(t *testing.T) {
	pool, metadata := setUp(t)
	store(t, pool,
		listed{name: "1", owner: bobID, size: 1}, listed{name: "2", owner: aliceID, size: 2}, listed{name: "3", owner: bobID, size: 3},
		listed{name: "4", owner: aliceID, size: 4}, listed{name: "5", owner: bobID, size: 5},
	)
	service := pageService(metadata)

	// Bob's file after Alice's last one must not announce another page.
	page, err := service.Page(t.Context(), alice, "avatars", objects.PageRequest{Sort: "size", Limit: 2})

	require.NoError(t, err)
	assert.Equal(t, []string{"2", "4"}, names(page.Objects))
	assert.Nil(t, page.NextAfter)
}

func TestRightsAndFilesMayChangeBetweenTwoPages(t *testing.T) {
	tests := []struct {
		name   string
		change string
		caller objects.Caller
		want   []string
	}{
		{name: "nothing changed", change: "SELECT 1", caller: alice, want: []string{"3", "4"}},
		{name: "a next file is hidden", change: "UPDATE storage.objects SET owner = '" + bobID + "' WHERE name = '3'", caller: alice, want: []string{"4"}},
		{name: "the last file seen is deleted", change: "DELETE FROM storage.objects WHERE name = '2'", caller: alice, want: []string{"3", "4"}},
		{name: "every right is gone", change: "DROP POLICY own_avatars ON storage.objects", caller: alice, want: []string{}},
		{name: "someone else's cursor", change: "SELECT 1", caller: bob, want: []string{"5"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			pool, metadata := setUp(t)
			store(t, pool,
				listed{name: "1", owner: aliceID, size: 1}, listed{name: "2", owner: aliceID, size: 2}, listed{name: "3", owner: aliceID, size: 3},
				listed{name: "4", owner: aliceID, size: 4}, listed{name: "5", owner: bobID, size: 5},
			)
			service := pageService(metadata)
			request := objects.PageRequest{Sort: "size", Limit: 2}
			first, err := service.Page(t.Context(), alice, "avatars", request)
			require.NoError(t, err)
			require.NotNil(t, first.NextAfter)

			_, err = pool.Exec(t.Context(), test.change)
			require.NoError(t, err)
			request.After = *first.NextAfter
			second, err := service.Page(t.Context(), test.caller, "avatars", request)

			require.NoError(t, err)
			assert.Equal(t, test.want, names(second.Objects))
			assert.Nil(t, second.NextAfter)
		})
	}
}

// BenchmarkPage lists a bucket of a million files, for service_role and for a user who sees a
// thousand of them. Filling it takes about 30 seconds.
func BenchmarkPage(b *testing.B) {
	pool, metadata := setUp(b)
	_, err := pool.Exec(b.Context(), `
		INSERT INTO storage.objects (bucket_id, name, owner, file_id, size, content_type, created_at, updated_at)
		SELECT 'avatars', 'user-' || number % 1000 || '/Photos/' || md5(number::text) || CASE number % 1000 WHEN 7 THEN ' Été.JPG' ELSE '.jpg' END,
			('00000000-0000-4000-8000-' || lpad(to_hex(number % 1000), 12, '0'))::uuid, gen_random_uuid(), (random() * 5e6)::bigint,
			'image/jpeg', now() - random() * interval '300 days', now() - random() * interval '300 days'
		FROM generate_series(1, 1000000) AS number`)
	require.NoError(b, err)
	_, err = pool.Exec(b.Context(), "VACUUM ANALYZE storage.objects")
	require.NoError(b, err)
	pages := pageService(metadata)
	requests := []struct {
		name    string
		request objects.PageRequest
	}{
		{name: "name", request: objects.PageRequest{Sort: "name"}},
		{name: "size", request: objects.PageRequest{Sort: "size"}},
		{name: "updated_at desc", request: objects.PageRequest{Sort: "updated_at", Order: "desc"}},
		{name: "folder by size", request: objects.PageRequest{Prefix: "user-10/", Sort: "size"}},
		{name: "common text by name", request: objects.PageRequest{Search: "PHOTOS"}},
		{name: "rare text by name", request: objects.PageRequest{Search: "été"}},
		{name: "absent text by name", request: objects.PageRequest{Search: "zzz"}},
		{name: "absent text by size", request: objects.PageRequest{Search: "zzz", Sort: "size"}},
		{name: "absent text in a folder", request: objects.PageRequest{Prefix: "user-10/", Search: "zzz"}},
	}
	callers := []struct {
		name   string
		caller objects.Caller
	}{{name: "service", caller: service}, {name: "user", caller: alice}}
	for _, caller := range callers {
		for _, each := range requests {
			each.request.Limit = 100
			b.Run(caller.name+"/"+each.name, func(b *testing.B) {
				slowest := time.Duration(0)
				for b.Loop() {
					start := time.Now()
					_, err := pages.Page(b.Context(), caller.caller, "avatars", each.request)
					require.NoError(b, err)
					slowest = max(slowest, time.Since(start))
				}
				b.ReportMetric(float64(slowest.Milliseconds()), "slowest-ms")
			})
		}
	}
}
