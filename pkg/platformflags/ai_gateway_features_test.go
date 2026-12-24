package platformflags

import "testing"

func TestAIGatewayFeaturesDefaultOff(t *testing.T) {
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
	base := NewSet(map[string]Definition{AIGateway: on})
	for i, key := range features {
		spec, ok := Lookup(key)
		if !ok || spec.Default.Enabled || spec.Default.Default || base.Snapshot().GloballyEnabled(key) {
			t.Fatalf("%s must be off even with the gateway enabled", key)
		}
		// Each switch controls just its own capability. The handlers also
		// enforce prerequisites such as task canaries and plan entitlement.
		flags := NewSet(map[string]Definition{AIGateway: on, key: on})
		for j, other := range features {
			if flags.Enabled(other, Subject{AccountID: acctA}) != (i == j) {
				t.Fatalf("enabling %s produced an unexpected result for %s", key, other)
			}
		}
	}
}
