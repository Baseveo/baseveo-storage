package objects_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/baseveo/baseveo-storage/internal/objects"
)

type pageAnswer struct {
	Objects []struct {
		Name string `json:"name"`
	} `json:"objects"`
	NextAfter *string `json:"next_after"`
	Error     string  `json:"error"`
	Reason    string  `json:"reason"`
	Parameter string  `json:"parameter"`
	Expected  []string
}

func (server testServer) page(t *testing.T, parameters url.Values) (int, pageAnswer) {
	t.Helper()
	recorder := server.send(t, http.MethodGet, "/list/avatars?"+parameters.Encode(), nil, aliceHeaders)
	var answer pageAnswer
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &answer), recorder.Body.String())
	return recorder.Code, answer
}

func TestAListWithoutTheNewParametersStaysAnArray(t *testing.T) {
	server := newTestServer()

	recorder := server.send(t, http.MethodGet, "/list/avatars?prefix=a&limit=5&offset=2", nil, aliceHeaders)

	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, "[]", recorder.Body.String())
}

func TestAnyNewParameterAsksForAPage(t *testing.T) {
	for _, parameter := range []string{"search=", "sort=name", "order=asc", "after="} {
		t.Run(parameter, func(t *testing.T) {
			server := newTestServer()

			recorder := server.send(t, http.MethodGet, "/list/avatars?"+parameter, nil, aliceHeaders)

			assert.Equal(t, http.StatusOK, recorder.Code)
			assert.JSONEq(t, `{"objects":[],"next_after":null}`, recorder.Body.String())
			// One more than the default limit, to know whether a page follows.
			assert.Equal(t, objects.SearchOptions{Sort: objects.SortByName, Limit: 101}, server.metadata.lastSearch)
		})
	}
}

func TestPagesFollowEachOtherUntilTheLast(t *testing.T) {
	for _, sort := range []string{"name", "size", "created_at", "updated_at"} {
		t.Run(sort, func(t *testing.T) {
			server := newTestServer()
			for _, name := range []string{"a", "b", "c", "d"} {
				server.upload(t, "/object/avatars/"+name, "x")
			}
			parameters := url.Values{"sort": {sort}, "limit": {"2"}}

			_, first := server.page(t, parameters)
			require.NotNil(t, first.NextAfter)
			parameters.Set("after", *first.NextAfter)
			_, second := server.page(t, parameters)

			assert.Equal(t, "b", first.Objects[1].Name)
			assert.Equal(t, "c", second.Objects[0].Name)
			assert.Len(t, second.Objects, 2)
			assert.Nil(t, second.NextAfter, "an exactly full last page has none after it")
		})
	}
}

func encoded(cursor string) string { return base64.RawURLEncoding.EncodeToString([]byte(cursor)) }

func TestPageRefusesWhatItCannotApply(t *testing.T) {
	tests := []struct {
		name       string
		parameters url.Values
		reason     string
		parameter  string
		expected   []string
	}{
		{name: "unknown field", parameters: url.Values{"sort": {"owner"}}, reason: "unknown_sort_field", parameter: "sort", expected: []string{"name", "size", "created_at", "updated_at"}},
		{name: "unknown order", parameters: url.Values{"order": {"up"}}, reason: "unknown_sort_order", parameter: "order", expected: []string{"asc", "desc"}},
		{name: "offset", parameters: url.Values{"search": {"a"}, "offset": {"0"}}, reason: "unexpected_parameter", parameter: "offset"},
		{name: "limit over 1000", parameters: url.Values{"search": {"a"}, "limit": {"1001"}}, reason: "out_of_range", parameter: "limit"},
		{name: "zero limit", parameters: url.Values{"search": {"a"}, "limit": {"0"}}, reason: "out_of_range", parameter: "limit"},
		{name: "limit that is no number", parameters: url.Values{"search": {"a"}, "limit": {"ten"}}, reason: "invalid_integer", parameter: "limit"},
		{name: "null character", parameters: url.Values{"search": {"a\x00"}}, reason: "invalid_text", parameter: "search"},
		{name: "invalid UTF-8", parameters: url.Values{"search": {""}, "prefix": {"\xff"}}, reason: "invalid_text", parameter: "prefix"},
		{name: "search longer than a name", parameters: url.Values{"search": {strings.Repeat("a", 1025)}}, reason: "invalid_text", parameter: "search"},
		{name: "cursor that is no base64", parameters: url.Values{"after": {"é"}}, reason: "invalid_cursor", parameter: "after"},
		{name: "cursor that is no JSON", parameters: url.Values{"after": {encoded("a")}}, reason: "invalid_cursor", parameter: "after"},
		{name: "cursor without a name", parameters: url.Values{"after": {encoded("{}")}}, reason: "invalid_cursor", parameter: "after"},
		{name: "cursor with a null character", parameters: url.Values{"after": {encoded(`{"n":"a\u0000"}`)}}, reason: "invalid_cursor", parameter: "after"},
		{name: "cursor with a size that is none", parameters: url.Values{"sort": {"size"}, "after": {encoded(`{"n":"a","v":"big"}`)}}, reason: "invalid_cursor", parameter: "after"},
		{name: "cursor with a date that is none", parameters: url.Values{"sort": {"created_at"}, "after": {encoded(`{"n":"a","v":"0000-01-01T00:00:00Z"}`)}}, reason: "invalid_cursor", parameter: "after"},
		{name: "cursor of no list", parameters: url.Values{"after": {encoded(`{"n":"a"}`)}}, reason: "invalid_cursor", parameter: "after"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := newTestServer()

			status, answer := server.page(t, test.parameters)

			assert.Equal(t, http.StatusBadRequest, status)
			assert.Equal(t, "invalid_input", answer.Error)
			assert.Equal(t, test.reason, answer.Reason)
			assert.Equal(t, test.parameter, answer.Parameter)
			assert.Equal(t, test.expected, answer.Expected)
			assert.Zero(t, server.metadata.calls)
		})
	}
}

func TestACursorOnlyContinuesItsOwnList(t *testing.T) {
	server := newTestServer()
	server.upload(t, "/object/avatars/a/1", "x")
	server.upload(t, "/object/avatars/a/2", "x")
	list := url.Values{"prefix": {"a/"}, "search": {"x"}, "sort": {"size"}, "order": {"desc"}, "limit": {"1"}}
	_, first := server.page(t, list)
	require.NotNil(t, first.NextAfter)
	tests := []struct {
		name       string
		parameter  string
		value      string
		wantStatus int
	}{
		{name: "other prefix", parameter: "prefix", value: "a", wantStatus: http.StatusBadRequest},
		{name: "other search", parameter: "search", value: "y", wantStatus: http.StatusBadRequest},
		{name: "other field", parameter: "sort", value: "name", wantStatus: http.StatusBadRequest},
		{name: "other order", parameter: "order", value: "asc", wantStatus: http.StatusBadRequest},
		{name: "other limit", parameter: "limit", value: "50", wantStatus: http.StatusOK},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parameters := url.Values{"after": {*first.NextAfter}}
			for name, value := range list {
				parameters[name] = value
			}
			parameters[test.parameter] = []string{test.value}

			status, _ := server.page(t, parameters)

			assert.Equal(t, test.wantStatus, status)
		})
	}

	recorder := server.send(t, http.MethodGet, "/list/logos?"+url.Values{"after": {*first.NextAfter}, "prefix": {"a/"}, "search": {"x"}, "sort": {"size"}, "order": {"desc"}}.Encode(), nil, aliceHeaders)
	assert.Equal(t, http.StatusBadRequest, recorder.Code, "other bucket")
}
