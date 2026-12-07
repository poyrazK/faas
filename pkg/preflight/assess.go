package preflight

import (
	"fmt"
	"io/fs"

	"github.com/onebox-faas/faas/pkg/frameworkprofile"
)

// Assess runs the full static check over a source tree: framework inference
// first, then the contract disqualifiers. The worst finding sets the headline
// level, so a single red outranks any number of ambers.
func Assess(fsys fs.FS) (Verdict, error) {
	profile, err := frameworkprofile.Analyze(fsys)
	if err != nil {
		return Verdict{}, fmt.Errorf("preflight analyze source: %w", err)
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
