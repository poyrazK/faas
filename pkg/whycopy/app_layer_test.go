package whycopy

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261130120000: an app layer over the cap names its largest parts and
// the smallest plan that holds it.
func TestDecorate_AppLayerTooLarge_NamesPartsAndPlan(t *testing.T) {
	b := api.AppLayerBreakdown{
		Plan: api.PlanFree, CapMB: 256, RequiredMB: 1300,
		Parts: []api.AppLayerPart{
			{Name: "@prisma/engines", Bytes: 112 << 20},
			{Name: "node-sql-parser", Bytes: 88 << 20},
			{Name: "app/server.js", Bytes: 2000},
		},
		FitsPlan: api.PlanPro, FitsCapMB: 1536,
	}
	p := api.NewProblem(0, api.CodeAppLayerTooBig, "title", "detail")
	Decorate(p, api.CodeAppLayerTooBig, b)
	for _, want := range []string{"needs 1300 MB", "free plan's app filesystem holds 256 MB", "@prisma/engines 112 MB, node-sql-parser 88 MB, app/server.js 2 KB"} {
		if !strings.Contains(p.Why, want) {
			t.Errorf("Why missing %q: %q", want, p.Why)
		}
	}
	if !strings.Contains(p.Fix, "move to the pro plan, whose app filesystem holds 1536 MB: `gregale billing plan pro`") {
		t.Errorf("Fix missing the plan: %q", p.Fix)
	}

	// No plan holds it: say so instead of naming one.
	b.FitsPlan, b.FitsCapMB = "", 0
	p = api.NewProblem(0, api.CodeAppLayerTooBig, "title", "detail")
	Decorate(p, api.CodeAppLayerTooBig, b)
	if !strings.Contains(p.Fix, "no plan's app filesystem holds this build") || strings.Contains(p.Fix, "billing plan") {
		t.Errorf("Fix = %q", p.Fix)
	}

	// Long names stay within the CLI's 512 bytes.
	long := b
	long.Parts = nil
	for i := range 5 {
		long.Parts = append(long.Parts, api.AppLayerPart{Name: strings.Repeat("x", 200) + string(rune('a'+i)), Bytes: 1 << 30})
	}
	p = api.NewProblem(0, api.CodeAppLayerTooBig, "title", "detail")
	Decorate(p, api.CodeAppLayerTooBig, long)
	if len(p.Why) > 512 {
		t.Errorf("Why is %d bytes with long names: %q", len(p.Why), p.Why)
	}

	// Without a breakdown the static copy stays.
	p = api.NewProblem(0, api.CodeAppLayerTooBig, "title", "detail")
	Decorate(p, api.CodeAppLayerTooBig, nil)
	if !strings.Contains(p.Fix, "install production dependencies only") {
		t.Errorf("static Fix lost: %q", p.Fix)
	}
}
