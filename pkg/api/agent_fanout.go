package api

// Fan-out of an agent run (ADR-20261224162000): several candidate runs of
// one task, of which the best one's outputs are kept and delivered.

// Ways to pick the winner among the candidates that passed.
const (
	// AgentFanoutPickCheapest takes the lowest model spend, then the
	// shortest run. The default.
	AgentFanoutPickCheapest = "cheapest"
	// AgentFanoutPickFirst takes the first candidate that passes and
	// cancels the others.
	AgentFanoutPickFirst = "first"
	// AgentFanoutPickJudge has one more run compare the candidates.
	AgentFanoutPickJudge = "judge"
	// AgentFanoutPickEscalate runs one candidate at a time and starts the
	// next only when the one before did not pass; the one that passes wins.
	AgentFanoutPickEscalate = "escalate"
	// AgentFanoutPickedOnly is reported when one candidate passed, so there
	// was nothing to compare. It cannot be asked for.
	AgentFanoutPickedOnly = "only"
	// AgentFanoutPickedPerson is reported when a person chose the winner
	// after the run had ended. It cannot be asked for.
	AgentFanoutPickedPerson = "person"
)

// What a later candidate of an escalation starts with.
const (
	// AgentFanoutRetryFeedback tells it why the earlier ones did not pass,
	// with the end of their tests' output. The default.
	AgentFanoutRetryFeedback = "feedback"
	// AgentFanoutRetryFresh tells it nothing of them.
	AgentFanoutRetryFresh = "fresh"
)

// AgentFanout runs a task Count times and keeps one result. Variants names
// the harness presets the candidates take turns on; empty: the agent's own
// harness. Count 0 runs each variant once. Count 1 on a run, with nothing
// else, turns off the fan-out its agent version declares.
type AgentFanout struct {
	// Extend, only on a run, takes what the run leaves out from the fan-out
	// of the version it uses; without it the run's replaces that as a whole.
	Extend   bool     `json:"extend,omitempty"`
	Count    int      `json:"count,omitempty"`
	Variants []string `json:"variants,omitempty"`
	// Checks must all hold for a candidate's result.json.
	Checks []AgentTestExpect `json:"checks,omitempty"`
	// Test is a shell command that runs on a copy of each candidate's files
	// in a VM of its own, without models or tools. Exit code 0 passes.
	Test string `json:"test,omitempty"`
	Pick string `json:"pick,omitempty"`
	// Retry is what a later candidate hears of the earlier ones, under
	// escalate.
	Retry string `json:"retry,omitempty"`
	// AIBudgetMillicents caps the model spend of all the runs together, the
	// judge's included. 0: only the agent's cap on each run applies.
	AIBudgetMillicents int64             `json:"ai_budget_millicents,omitempty"`
	Judge              *AgentFanoutJudge `json:"judge,omitempty"`
}

// AgentFanoutJudge sets up the run that compares candidates. Preset is its
// harness, the agent's own when empty; Instructions say what matters.
type AgentFanoutJudge struct {
	Preset       string `json:"preset,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

// Roles of a fan-out's member runs.
const (
	AgentFanoutCandidate = "candidate"
	AgentFanoutTest      = "test"
	AgentFanoutJudgeRun  = "judge"
)

// Verdicts on a candidate. A stopped one could no longer win: under
// cheapest, it had already spent more than one that passed.
const (
	AgentFanoutPassed  = "passed"
	AgentFanoutFailed  = "failed"
	AgentFanoutStopped = "stopped"
)

// AgentRunFanout is the state of a run that fans out.
type AgentRunFanout struct {
	Pick string `json:"pick"`
	// Count is how many candidates it may run. Under escalate, Candidates
	// lists only those that were started.
	Count              int                       `json:"count,omitempty"`
	AIBudgetMillicents int64                     `json:"ai_budget_millicents,omitempty"`
	Candidates         []AgentRunFanoutCandidate `json:"candidates"`
	JudgeRunID         string                    `json:"judge_run_id,omitempty"`
	WinnerRunID        string                    `json:"winner_run_id,omitempty"`
	// AutomaticWinnerRunID is the winner that a person replaced; empty when
	// none passed, or when nobody chose another.
	AutomaticWinnerRunID string `json:"automatic_winner_run_id,omitempty"`
	// PickedBy is how the winner was found: only, first, cheapest, judge or
	// person.
	// A judge that gave no usable answer leaves cheapest.
	PickedBy string `json:"picked_by,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// AgentRunFanoutCandidate is one candidate. Verdict is empty until it is
// scored.
type AgentRunFanoutCandidate struct {
	RunID                string `json:"run_id"`
	Preset               string `json:"preset,omitempty"`
	State                string `json:"state"`
	Verdict              string `json:"verdict,omitempty"`
	Reason               string `json:"reason,omitempty"`
	TestRunID            string `json:"test_run_id,omitempty"`
	ModelSpendMillicents int64  `json:"model_spend_millicents"`
}

// AgentRunFanoutMember says which fan-out a run belongs to and as what.
type AgentRunFanoutMember struct {
	RunID string `json:"run_id"`
	Role  string `json:"role"`
}

// ChooseAgentRunWinnerRequest makes a candidate the winner of a run that
// fanned out and has ended.
type ChooseAgentRunWinnerRequest struct {
	RunID string `json:"run_id"`
	// Deliver sends the candidate's result to where the agent delivers.
	Deliver bool `json:"deliver,omitempty"`
}

// Refusals of a chosen winner.
const (
	CodeAgentRunNotFanout        = "agent_run_not_fanout"
	CodeAgentRunCandidateInvalid = "agent_run_candidate_invalid"
	CodeAgentRunNoDeliveries     = "agent_run_no_deliveries"
	CodeAgentRunDelivering       = "agent_run_delivering"
)

// CodeAgentRunFanoutUnavailable refuses a fan-out while it is not released.
const CodeAgentRunFanoutUnavailable = "agent_run_fanout_unavailable"
