package state_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209184217 §5 — a release that breaks many long-named tools
// stores a capped list that fits the notices column's 16 KiB CHECK, so one
// contract check can never fail every app's queue.
func TestAPIConsumerBreakingToolsFitTheColumn(t *testing.T) {
	type change struct {
		Tool     string `json:"tool"`
		Severity string `json:"severity"`
	}
	var many []change
	for i := range 300 {
		many = append(many, change{Tool: fmt.Sprintf("t%03d_%s", i, strings.Repeat("é", 60)), Severity: "breaking"},
			change{Tool: fmt.Sprintf("info%03d", i), Severity: "info"})
	}
	raw, _ := json.Marshal(many)
	tools := state.APIConsumerBreakingTools(raw)
	encoded, _ := json.Marshal(tools)
	if len(tools) == 0 || len(tools) > api.ConsumerEmailNoticeMaxTools || len(encoded) > api.ConsumerEmailNoticeToolsMaxBytes {
		t.Fatalf("%d tools, %d bytes", len(tools), len(encoded))
	}
	if tools[0] != many[0].Tool {
		t.Fatalf("first tool = %q, want the first breaking tool in order", tools[0])
	}
	small, _ := json.Marshal([]change{{Tool: "b", Severity: "breaking"}, {Tool: "a", Severity: "breaking"}, {Tool: "c", Severity: "info"}})
	if got := state.APIConsumerBreakingTools(small); strings.Join(got, ",") != "a,b" {
		t.Fatalf("small = %v", got)
	}
}
