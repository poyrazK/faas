package whycopy

import (
	"strings"
	"testing"
	"unicode/utf8"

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
	if !strings.Contains(p.Fix, "move to the pro plan, which holds it: `gregale billing plan pro`") || strings.Contains(p.Fix, "devDependencies") {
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

	// A full-rootfs image over the plan's ceiling on files names that limit.
	ceiling := api.AppLayerBreakdown{Plan: api.PlanHobby, CapMB: 256, RequiredMB: 300, Ceiling: true,
		Parts: []api.AppLayerPart{{Name: "usr/lib", Bytes: 200 << 20}}, FitsPlan: api.PlanPro}
	p = api.NewProblem(0, api.CodeAppLayerTooBig, "title", "detail")
	Decorate(p, api.CodeAppLayerTooBig, ceiling)
	if !strings.Contains(p.Why, "files take 300 MB and the hobby plan allows 256 MB of files in a full-rootfs image") {
		t.Errorf("ceiling Why = %q", p.Why)
	}

	// A whole image (a Dockerfile not on Gregale's runtime base) counts its
	// base image: the copy says so and leads with deploying without the
	// Dockerfile, not with trimming dependencies (prod 2026-12-04).
	whole := b
	whole.FullRootfs, whole.FitsPlan = true, api.PlanHobby
	p = api.NewProblem(0, api.CodeAppLayerTooBig, "title", "detail")
	Decorate(p, api.CodeAppLayerTooBig, whole)
	if !strings.HasPrefix(p.Why, "the whole image counts, its base image included; this build needs 1300 MB") {
		t.Errorf("full-rootfs Why = %q", p.Why)
	}
	if !strings.HasPrefix(p.Fix, "• for Node, Python or Go source, deploy without the Dockerfile") ||
		!strings.Contains(p.Fix, "smaller base image") || !strings.Contains(p.Fix, "`gregale billing plan hobby`") ||
		strings.Contains(p.Fix, "largest dependencies") {
		t.Errorf("full-rootfs Fix = %q", p.Fix)
	}
	if len(p.Fix) > 512 {
		t.Errorf("full-rootfs Fix is %d bytes", len(p.Fix))
	}
	long.FullRootfs = true
	p = api.NewProblem(0, api.CodeAppLayerTooBig, "title", "detail")
	Decorate(p, api.CodeAppLayerTooBig, long)
	if len(p.Why) > 512 {
		t.Errorf("full-rootfs Why is %d bytes with long names: %q", len(p.Why), p.Why)
	}

	// Names from the image may be any bytes: the copy stays valid UTF-8,
	// and a long name is cut on a character boundary.
	odd := b
	odd.Parts = []api.AppLayerPart{
		{Name: "app/caf\xe9", Bytes: 1 << 20},
		{Name: strings.Repeat("é", 40), Bytes: 1 << 20},
	}
	p = api.NewProblem(0, api.CodeAppLayerTooBig, "title", "detail")
	Decorate(p, api.CodeAppLayerTooBig, odd)
	if !utf8.ValidString(p.Why) {
		t.Errorf("Why is not valid UTF-8: %q", p.Why)
	}

	// Without a breakdown the static copy stays.
	p = api.NewProblem(0, api.CodeAppLayerTooBig, "title", "detail")
	Decorate(p, api.CodeAppLayerTooBig, nil)
	if !strings.Contains(p.Fix, "install production dependencies only") {
		t.Errorf("static Fix lost: %q", p.Fix)
	}
}
