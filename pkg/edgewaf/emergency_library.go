package edgewaf

import (
	_ "embed"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

// emergencyLibraryJSON is the starter set of WAF emergency rules for widely
// exploited CVEs (deploy/waf-emergency/README.md). It ships in gregalectl so
// an operator adds a vetted rule by its id, from any machine, with the same
// text TestEmergencyLibrary and the false-positive corpus checked.
//
//go:embed emergency_library.json
var emergencyLibraryJSON []byte

// EmergencyLibrary returns the starter rules, every one in observe.
func EmergencyLibrary() (api.EdgeWAFEmergencyRuleSet, error) {
	return api.ParseEdgeWAFEmergencyRuleSet(emergencyLibraryJSON)
}

// EmergencyLibraryRule returns the library rule with the given id.
func EmergencyLibraryRule(id string) (api.EdgeWAFEmergencyRule, bool, error) {
	set, err := EmergencyLibrary()
	if err != nil {
		return api.EdgeWAFEmergencyRule{}, false, err
	}
	i := slices.IndexFunc(set.Rules, func(r api.EdgeWAFEmergencyRule) bool { return r.ID == id })
	if i < 0 {
		return api.EdgeWAFEmergencyRule{}, false, nil
	}
	return set.Rules[i], true, nil
}
