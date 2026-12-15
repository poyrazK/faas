package releasedatastores

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/reposcan"
)

// An atomic release may carry datastores only when it leaves them as they
// are (ADR-20261019120004 amendment 2).
func TestVerify(t *testing.T) {
	declared := []reposcan.Managed{{Name: "DB", Kind: "postgres"}, {Name: "search", Kind: "elasticsearch"}}
	known := Record{Names: []string{"db", "search"}, Known: true}
	for _, tc := range []struct {
		name     string
		declared []reposcan.Managed
		record   Record
		pending  []string
		want     string
	}{
		{"no datastores, never recorded", nil, Record{}, nil, ""},
		{"no datastores, recorded empty", nil, Record{Known: true}, nil, ""},
		{"bound and unprovided, unchanged", declared, known, nil, ""},
		{"never recorded", declared, Record{}, nil, "before Gregale recorded them"},
		{"added", declared, Record{Names: []string{"db"}, Known: true}, nil, "search is new"},
		{"removed", declared[:1], known, nil, "search was removed"},
		{"all removed", nil, known, nil, "db, search was removed"},
		{"not bound yet", declared, known, []string{"DB"}, "db is not provided and bound yet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Verify(tc.declared, tc.record, tc.pending)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "without --atomic") {
				t.Fatalf("err = %v, want %q and the remedy", err, tc.want)
			}
		})
	}
}
