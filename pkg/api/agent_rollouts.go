package api

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// Gradual rollouts of an agent's new version (ADR-20261223120000 §11). While
// one runs, the version of the app's release takes a share of the runs and
// the version before it takes the rest.

// AgentRolloutSettings is `rollout` of an agent in gregale.yaml.
type AgentRolloutSettings struct {
	// Share is the percent of runs the new version takes, and Runs the
	// finished ones it needs before it takes all.
	Share int `json:"share"`
	Runs  int `json:"runs"`
	// MaxSpendIncrease is how many percent more model spend per run than the
	// old version's is still accepted; 0 does not compare spend.
	MaxSpendIncrease int `json:"max_spend_increase,omitempty"`
	// MaxScoreDrop is how many points of 100 the new version's average on any
	// criterion of its scoring may be below the old version's; 0 does not
	// compare scores.
	MaxScoreDrop int `json:"max_score_drop,omitempty"`
}

// States of a rollout. A superseded one ended because its version is no
// longer the released one.
const (
	AgentRolloutRunning    = "running"
	AgentRolloutCompleted  = "completed"
	AgentRolloutReverted   = "reverted"
	AgentRolloutSuperseded = "superseded"
)

// Why a rollout ended. A completed one without a reason had its runs.
const (
	AgentRolloutReasonFailures = "failures"
	AgentRolloutReasonSpend    = "spend"
	AgentRolloutReasonPerson   = "person"
	AgentRolloutReasonScore    = "score"
)

// Actions of POST /v1/agents/{agent}/rollout.
const (
	// AgentRolloutPromote gives the new version all runs now, also after it
	// went back.
	AgentRolloutPromote = "promote"
	// AgentRolloutRollback gives the old version all runs.
	AgentRolloutRollback = "rollback"
)

// CodeAgentRolloutNotFound: the agent has no rollout, or none that the action
// can change.
const CodeAgentRolloutNotFound = "agent_rollout_not_found"

const (
	// AgentRolloutPoll is how often the worker looks for rollouts to judge,
	// and AgentRolloutCheck how often it looks at each one.
	AgentRolloutPoll  = 10 * time.Second
	AgentRolloutCheck = 30 * time.Second
)

// AgentRolloutSide is one version in a rollout. Its runs are the finished
// ones that were compared.
type AgentRolloutSide struct {
	Version              int   `json:"version"`
	Finished             int   `json:"finished"`
	Failed               int   `json:"failed"`
	ModelSpendMillicents int64 `json:"model_spend_millicents"`
	// Scores are the model's grades of the runs since the rollout started, by
	// criterion. Only a rollout with MaxScoreDrop has them.
	Scores []AgentRolloutScore `json:"scores,omitempty"`
}

// AgentRolloutScore is the average grade, from 0 to 1, of a version's graded
// runs on one criterion.
type AgentRolloutScore struct {
	Name    string  `json:"name"`
	Runs    int     `json:"runs"`
	Average float64 `json:"average"`
}

// AgentRollout is GET /v1/agents/{agent}/rollout: the agent's newest gradual
// rollout.
type AgentRollout struct {
	Agent    string               `json:"agent"`
	State    string               `json:"state"`
	Reason   string               `json:"reason,omitempty"`
	Settings AgentRolloutSettings `json:"settings"`
	Old      AgentRolloutSide     `json:"old"`
	New      AgentRolloutSide     `json:"new"`
	// StartedAt is the first run since the new version was released.
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// WorstAgentRolloutDrop is the criterion on which the new version's average
// fell furthest below the old version's, of those with enough graded runs on
// both sides, and by how much. ok is false when none can be compared or none
// fell.
func WorstAgentRolloutDrop(r AgentRollout) (name string, before, after float64, ok bool) {
	var worst float64
	for _, now := range r.New.Scores {
		for _, was := range r.Old.Scores {
			if was.Name != now.Name || was.Runs < AgentRolloutScoreRunsMin || now.Runs < AgentRolloutScoreRunsMin {
				continue
			}
			if drop := was.Average - now.Average; drop > worst {
				name, before, after, worst, ok = now.Name, was.Average, now.Average, drop, true
			}
		}
	}
	return name, before, after, ok
}

// AgentRolloutRequest is POST /v1/agents/{agent}/rollout.
type AgentRolloutRequest struct {
	Action string `json:"action"`
}

// GetAgentRollout reads an agent's newest gradual rollout.
func (c *Client) GetAgentRollout(ctx context.Context, agent string) (AgentRollout, error) {
	var out AgentRollout
	return out, c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(agent)+"/rollout", nil, &out)
}

// ChangeAgentRollout promotes or rolls back an agent's new version.
func (c *Client) ChangeAgentRollout(ctx context.Context, agent, action string) (AgentRollout, error) {
	var out AgentRollout
	return out, c.do(ctx, http.MethodPost, "/v1/agents/"+url.PathEscape(agent)+"/rollout", AgentRolloutRequest{Action: action}, &out)
}
