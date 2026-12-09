package postgresrehearsal

import (
	"path"

	"github.com/onebox-faas/faas/pkg/api"
)

// DescribeTrafficSetup uses the base workload for activation and a candidate
// preview for setup guidance. A nil candidate means its source is unverified.
func DescribeTrafficSetup(root string, base PRSource, baseFinding *PRFinding, candidate *PRTrafficPreview) *api.PostgresMigrationTrafficSetup {
	switch {
	case baseFinding != nil:
		if baseFinding.Path == PRTrafficPath {
			return trafficSetup(root, api.PostgresMigrationTrafficSetupInvalid, baseFinding.Code, "base")
		}
		return nil
	case base.Traffic != nil:
		setup := trafficSetup(root, api.PostgresMigrationTrafficSetupEnabled, "traffic_workload_enabled", "base")
		setup.Coverage = base.Traffic.Coverage
		for _, workload := range base.Traffic.Workloads {
			setup.Workloads = append(setup.Workloads, workload.Name)
		}
		return setup
	case candidate == nil:
		return nil
	case candidate.Finding != nil:
		return trafficSetup(root, api.PostgresMigrationTrafficSetupInvalid, candidate.Finding.Code, "head")
	case candidate.Present:
		return trafficSetup(root, api.PostgresMigrationTrafficSetupPendingBaseMerge, "traffic_workload_pending_base_merge", "head")
	default:
		return trafficSetup(root, api.PostgresMigrationTrafficSetupDisabled, "traffic_workload_missing", "")
	}
}

func trafficSetup(root, status, code, revision string) *api.PostgresMigrationTrafficSetup {
	return &api.PostgresMigrationTrafficSetup{Status: status, Code: code, Revision: revision,
		Path: path.Join(root, PRTrafficPath), NextAction: api.PostgresMigrationTrafficSetupAction(status, code)}
}
