// adr: 20261224162000

package agenttries

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFindTakesANumberOrRunID(t *testing.T) {
	candidates := []api.AgentRunFanoutCandidate{{RunID: "c-1"}, {RunID: "c-2"}}
	for try, want := range map[string]int{"1": 1, "2": 2, "c-2": 2, "0": 0, "3": 0, "-1": 0, "c-3": 0, "": 0} {
		got, err := Find(candidates, try)
		if (err == nil) != (want > 0) || (err == nil && got != want) {
			t.Errorf("Find(%q) = %d, %v; want %d", try, got, err, want)
		}
	}
}
