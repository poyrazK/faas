// adr: 20261223120000
package gregalemanifest

import (
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// AgentRolloutConfig rolls a new version of the agent out gradually: once the
// app's release has all traffic, the version takes Share percent of the runs
// until Runs of its runs have finished, and then all of them.
type AgentRolloutConfig struct {
	Share int `yaml:"share"`
	Runs  int `yaml:"runs"`
	// MaxSpendIncrease also sends the version back when its model spend per
	// run is that many percent above the old version's.
	MaxSpendIncrease *int `yaml:"max_spend_increase,omitempty"`
	// MaxScoreDrop also sends the version back when its average on a
	// criterion of scoring is that many points of 100 below the old
	// version's.
	MaxScoreDrop *int `yaml:"max_score_drop,omitempty"`
}

// RolloutSettings checks the agent's rollout; nil when it has none.
func (a *AgentConfig) RolloutSettings() (*api.AgentRolloutSettings, error) {
	r := a.Rollout
	if r == nil {
		return nil, nil
	}
	if r.Share < 1 || r.Share > api.AgentRolloutShareMax {
		return nil, fmt.Errorf("rollout.share must be the percent of runs the new version takes, from 1 to %d", api.AgentRolloutShareMax)
	}
	if r.Runs < api.AgentRolloutRunsMin || r.Runs > api.AgentRolloutRunsMax {
		return nil, fmt.Errorf("rollout.runs must be from %d to %d finished runs", api.AgentRolloutRunsMin, api.AgentRolloutRunsMax)
	}
	out := &api.AgentRolloutSettings{Share: r.Share, Runs: r.Runs}
	if r.MaxSpendIncrease != nil {
		if out.MaxSpendIncrease = *r.MaxSpendIncrease; out.MaxSpendIncrease < 1 || out.MaxSpendIncrease > api.AgentRolloutSpendIncreaseMax {
			return nil, fmt.Errorf("rollout.max_spend_increase must be a percent from 1 to %d", api.AgentRolloutSpendIncreaseMax)
		}
	}
	if r.MaxScoreDrop != nil {
		if out.MaxScoreDrop = *r.MaxScoreDrop; out.MaxScoreDrop < 1 || out.MaxScoreDrop > 100 {
			return nil, errors.New("rollout.max_score_drop must be from 1 to 100 points; 10 lets an average of 0.80 fall to 0.70")
		}
		if a.Scoring == nil {
			return nil, errors.New("rollout.max_score_drop needs scoring: it compares the grades that scoring gives")
		}
	}
	return out, nil
}
