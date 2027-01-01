package financial

import "time"

// PreviewStopping is a delayed response to recorded compute spending. It does
// not reserve charges or promise a strict monetary ceiling.
func PreviewStopping(p BudgetSpec) bool {
	return p.Mode == "monitored" && p.Action == "stop_previews" &&
		len(p.Meters) == 1 && p.Meters[0] == "compute"
}

// ActionPauseAndAsk holds paid work at the limit until a person raises or
// changes the budget (ADR-20270101150000 slice 2).
const ActionPauseAndAsk = "pause_and_ask"

// PausesWork reports a budget that, at its limit, refuses new sandboxes, agent
// runs and paid model calls, pauses running sandboxes and cancels runs.
// Deployed apps keep serving. Sandboxes and runs belong to no app, so a
// project or app budget holds only the model calls its apps make.
func PausesWork(p BudgetSpec) bool { return p.Mode == "monitored" && p.Action == ActionPauseAndAsk }

// BudgetStops reports a monitored budget whose limit records a stop decision.
func BudgetStops(p BudgetSpec) bool { return PreviewStopping(p) || PausesWork(p) }

func Monitored(p BudgetSpec) bool { return NotificationOnly(p) || BudgetStops(p) }

// BudgetEffect is the sentence an alert uses for what the budget does.
func BudgetEffect(p BudgetSpec) string {
	switch {
	case p.Action == ActionPauseAndAsk && p.Scope.Kind == "account":
		return "At the limit, new sandboxes, agent runs and paid model calls are refused, running sandboxes pause and agent runs are cancelled. Deployed apps keep serving. Raise the limit or change the budget to let work continue."
	case p.Action == ActionPauseAndAsk:
		return "At the limit, paid model calls from the apps this budget covers are refused. The apps keep serving. Raise the limit or change the budget to let the calls continue."
	case PreviewStopping(p):
		return "Matching previews stop at the budget limit; production continues."
	}
	return "Workloads continue running."
}

// BudgetStop is the immutable threshold decision. Corrections and unavailable
// evidence never silently resume work after this decision has been committed.
type BudgetStop struct {
	ID            string             `json:"id"`
	PolicyID      string             `json:"policy_id"`
	Revision      int64              `json:"revision"`
	PeriodStart   time.Time          `json:"period_start"`
	PeriodEnd     time.Time          `json:"period_end"`
	RequestedAt   time.Time          `json:"requested_at"`
	DrainDeadline time.Time          `json:"drain_deadline"`
	ResumeRule    string             `json:"resume_rule"`
	Evaluation    BudgetEvaluation   `json:"evaluation"`
	Targets       []BudgetStopTarget `json:"targets"`
}

// Enforced is recorded only after vmmd confirms teardown and the instance
// records no longer own resident resources. It is separate from notification.
type BudgetStopTarget struct {
	AppID         string    `json:"app_id"`
	EnvironmentID string    `json:"environment_id,omitempty"`
	State         string    `json:"state"`
	ObservedAt    time.Time `json:"observed_at"`
	ResidentCount int       `json:"resident_count"`
	LastError     string    `json:"last_error,omitempty"`
}
