package projection

import (
	"sort"
	"testing"
)

func searchNames(t *testing.T, hits []SearchHit) []string {
	t.Helper()
	names := make([]string, 0, len(hits))
	for _, hit := range hits {
		names = append(names, hit.Name)
	}
	sort.Strings(names)
	return names
}

func TestSearchMatchesWildcardCharactersLiterally(t *testing.T) {
	db := newTestDB(t)
	// Portable names forbid backslashes; TestEscapeLikePattern covers them.
	files := []string{"report 100%.txt", "report 100.txt", "a_b.txt", "axb.txt"}
	for i, name := range files {
		msgID := int64(101 + i)
		projectTrashOp(t, db, msgID, Op{
			Type: OpFileCommit, ProtocolVersion: 1, OpID: "put-" + name,
			Name: name, ContentMsgID: 9001 + int64(i), FileSize: 4,
		})
	}
	projectTrashOp(t, db, 200, Op{
		Type: OpFolderCommit, ProtocolVersion: 1, OpID: "mk-pct",
		Obj: "d:pct", Name: "50% off",
	})

	for _, tc := range []struct {
		query string
		want  []string
	}{
		{query: "100%", want: []string{"report 100%.txt"}},
		{query: "%", want: []string{"50% off", "report 100%.txt"}},
		{query: "a_b", want: []string{"a_b.txt"}},
		{query: `\`, want: []string{}},
		{query: "REPORT", want: []string{"report 100%.txt", "report 100.txt"}},
	} {
		hits, err := Search(db, testChan, tc.query, 50)
		if err != nil {
			t.Fatalf("Search(%q): %v", tc.query, err)
		}
		got := searchNames(t, hits)
		if len(got) != len(tc.want) {
			t.Fatalf("Search(%q) = %q, want %q", tc.query, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("Search(%q) = %q, want %q", tc.query, got, tc.want)
			}
		}
	}
}

func TestEscapeLikePattern(t *testing.T) {
	for in, want := range map[string]string{
		"plain": "plain",
		"100%":  `100\%`,
		"a_b":   `a\_b`,
		`a\b`:   `a\\b`,
	} {
		if got := escapeLikePattern(in); got != want {
			t.Fatalf("escapeLikePattern(%q) = %q, want %q", in, got, want)
		}
	}
}
