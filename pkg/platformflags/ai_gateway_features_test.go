package platformflags

import "testing"

// The switches are independent: each turns on or off only its own feature,
// whatever its default (TestAIEvaluationBetaDefaults).
func TestAIGatewayFeaturesAreIndependent(t *testing.T) {
	features := []string{
		AIGatewayModelComparisons,
		AIGatewayDevCredentialsAndCI,
		AIGatewayTaskOutcomes,
		AIGatewayTaskCanaries,
		AIGatewayCanaryPlanning,
		AIGatewayAgentRehearsals,
		AIGatewayCostPerQualityPass,
		AIGatewaySimulatedToolTrials,
		AIGatewayFallbackAnalysis,
		AIGatewayFreeAgents,
	}
	on := Definition{Enabled: true, Default: true}
	for i, key := range features {
		if _, ok := Lookup(key); !ok {
			t.Fatalf("%s is not in the catalog", key)
		}
		// The handlers also enforce prerequisites such as task canaries and
		// plan entitlement.
		stored := map[string]Definition{AIGateway: on}
		for _, other := range features {
			stored[other] = Definition{}
		}
		stored[key] = on
		flags := NewSet(stored)
		for j, other := range features {
			if flags.Enabled(other, Subject{AccountID: acctA}) != (i == j) {
				t.Fatalf("enabling %s produced an unexpected result for %s", key, other)
			}
		}
	}
}
