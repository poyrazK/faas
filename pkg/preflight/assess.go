package preflight

import (
	"fmt"
	"io/fs"

	"github.com/onebox-faas/faas/pkg/frameworkprofile"
)

// Assess runs the full static check over a source tree: framework inference
// first, then the contract disqualifiers. The worst finding sets the headline
// level, so a single red outranks any number of ambers. A repository of
// several services, or of one below the root, is answered per service.
func Assess(fsys fs.FS) (Verdict, error) {
	profile, err := frameworkprofile.Analyze(fsys)
	if err != nil {
		return Verdict{}, fmt.Errorf("preflight analyze source: %w", err)
	}
	if services := assessServices(fsys); services != nil {
		// The root is not the answer here; each service is. Repository-wide
		// observations stay at the top.
		verdict := Verdict{Level: LevelGreen, Profile: wireProfile(profile), Services: services}
		for _, service := range services {
			verdict.Level = worst(verdict.Level, service.Level)
		}
		verdict.Findings = InspectSupabase(fsys)
		return verdict, nil
	}
	verdict := Evaluate(profile)
	if finding, ok := nodeEntryFinding(fsys, profile); ok {
		verdict.Findings = append(verdict.Findings, finding)
		verdict.Level = worst(verdict.Level, finding.Level)
	}
	for _, finding := range ScanContract(fsys) {
		verdict.Findings = append(verdict.Findings, finding)
		verdict.Level = worst(verdict.Level, finding.Level)
	}
	verdict.Findings = append(verdict.Findings, InspectSupabase(fsys)...)
	return verdict, nil
}

// InspectSupabase returns informational findings only. These are migration
// planning signals, not container blockers or runtime authorization evidence.
func InspectSupabase(fsys fs.FS) []Finding {
	var findings []Finding
	for _, signal := range scanSupabase(fsys) {
		title, detail, remedy := supabaseRecommendation(signal.kind)
		findings = append(findings, Finding{
			Code: "supabase_" + signal.kind, Level: LevelGreen,
			Title: title, Detail: detail, Remedy: remedy, Sources: signal.sources,
		})
	}
	return findings
}
