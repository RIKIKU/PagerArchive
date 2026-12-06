package store

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// A177 (ADR 0027): with an album's or event's pages given, the search's
// condition on them loses its OR, so a generic plan can find them by id;
// without them, and in every order, the query is otherwise unchanged.
func TestSearchTextInIDs(t *testing.T) {
	sql, _, err := searchSQL(context.Background(), db.SearchMessagesParams{})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(searchInIDs.FindAllString(sql, -1)); n != 1 {
		t.Fatalf("the search query has %d conditions on in_ids, want 1", n)
	}
	if got := searchText(sql, newestFirst, false); got != sql {
		t.Error("without in_ids the query changed")
	}
	given := regexp.MustCompile(`\(\$\d+::bool AND m\.id = ANY\(\$\d+::bigint\[\]\)\)`)
	for o, orderBy := range map[order]string{newestFirst: searchOrderBySorted, oldestFirst: searchOldestFirstSorted, unorderedRows: "LIMIT"} {
		got := searchText(sql, o, true)
		if searchInIDs.MatchString(got) || !given.MatchString(got) {
			t.Errorf("order %d: in_ids' condition not rewritten", o)
		}
		if strings.Contains(got, "ORDER BY") != (o != unorderedRows) || !strings.Contains(got, orderBy) {
			t.Errorf("order %d: not ordered by %q", o, orderBy)
		}
	}
	if got := withIDsGiven(sql); !strings.Contains(got, searchOrderBy) || !given.MatchString(got) {
		t.Error("the counts' query: in_ids' condition not rewritten, or its order changed")
	}
}
