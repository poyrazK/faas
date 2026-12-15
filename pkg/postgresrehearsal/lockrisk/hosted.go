package lockrisk

import (
	"path"

	"github.com/onebox-faas/faas/pkg/api"
)

// HostedFindings supplies the same bounded advisories to hosted checks and
// local traffic replay so both select the same candidate migration.
func HostedFindings(root string, names []string, sql func(int, string) string) ([]Finding, bool) {
	findings := []Finding{}
	truncated := false
	for i, name := range names {
		for _, risk := range Analyze(path.Join(root, "migrations", name), sql(i, name)) {
			if !api.ValidPostgresMigrationLockRiskPath(risk.Path) {
				truncated = true
				continue
			}
			if len(findings) == api.MaxHostedPostgresMigrationLockRisks {
				return findings, true
			}
			findings = append(findings, risk)
		}
	}
	return findings, truncated
}
