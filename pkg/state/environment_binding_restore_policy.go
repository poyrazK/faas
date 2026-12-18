package state

import (
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func decodeEnvironmentObjectStorageProbes(body []byte) (map[string]api.RestoredObjectProbe, error) {
	var row struct {
		Probes map[string]api.RestoredObjectProbe `json:"environment_object_storage_probes"`
	}
	err := json.Unmarshal(body, &row)
	return row.Probes, err
}

func updatedEnvironmentObjectStorageProbes(existing map[string]api.RestoredObjectProbe, update api.SetBindingReleasePolicyRequest, now time.Time) map[string]api.RestoredObjectProbe {
	probes := make(map[string]api.RestoredObjectProbe)
	if update.Mode == "enforce" {
		for prefix, requirement := range update.ObjectStorageRequirements {
			probe, supplied := update.EnvironmentObjectStorageProbes[prefix]
			if !supplied {
				probe = existing[prefix]
			}
			if _, ok := probe.Match(prefix, requirement, now); ok {
				probes[prefix] = probe
			}
		}
	}
	return probes
}

func freezeEnvironmentObjectStorageProbes(binding *EnvironmentQualificationBindingContext, probes map[string]api.RestoredObjectProbe, now time.Time) error {
	for prefix, requirement := range binding.Policy.ObjectStorageRequirements {
		if _, _, restored := api.ParseRestoredObjectPolicy(requirement); !restored {
			continue
		}
		probe := probes[prefix]
		if _, ok := probe.Match(prefix, requirement, now); !ok {
			return ErrBindingReleaseRequired
		}
		if binding.EnvironmentObjectStorageProbes == nil {
			binding.EnvironmentObjectStorageProbes = make(map[string]api.RestoredObjectProbe)
		}
		binding.EnvironmentObjectStorageProbes[prefix] = probe
	}
	return nil
}
