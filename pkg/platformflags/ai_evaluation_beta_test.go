package platformflags

import "testing"

// ADR-20261223120000: the four AI evaluation features are beta, so with no
// operator write they are on for paid plans; the Free credential pilot and
// the features still in private testing stay off.
func TestAIEvaluationBetaDefaults(t *testing.T) {
	snap := NewSet(nil).Snapshot()
	on := func(key, plan string) bool {
		return snap.Enabled(key, Subject{AccountID: "11111111-1111-4111-8111-111111111111", Plan: plan})
	}
	for _, plan := range []string{"hobby", "pro", "scale"} {
		for _, key := range []string{AIGatewayModelComparisons, AIGatewayTaskOutcomes, AIGatewayTaskCanaries, AIGatewayDevCredentialsAndCI} {
			if !on(key, plan) {
				t.Errorf("%s is off for a %s account", key, plan)
			}
		}
		for _, key := range []string{AIGatewayCanaryPlanning, AIGatewayAgentRehearsals, AIGatewayCostPerQualityPass, AIGatewaySimulatedToolTrials, AIGatewayFallbackAnalysis} {
			if on(key, plan) {
				t.Errorf("%s is on for a %s account", key, plan)
			}
		}
	}
	if on(AIGatewayDevCredentialsAndCI, "free") {
		t.Error("the Free credential pilot is on by default")
	}
}
