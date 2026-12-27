package api

import (
	"encoding/json"
	"time"
)

// FunctionInvocationStatus is what a function reads about an invocation it
// sent with send(), at GET http://api.svc.gregale:10081/v1/invocations/{id}
// (ADR-20261112160000).
type FunctionInvocationStatus struct {
	ID          string          `json:"id"`
	State       string          `json:"state"`
	Done        bool            `json:"done"`
	Outcome     string          `json:"outcome,omitempty"`
	Attempts    int             `json:"attempts"`
	Result      json.RawMessage `json:"result,omitempty"`
	Error       string          `json:"error,omitempty"`
	CompletedAt *time.Time      `json:"completed_at,omitempty"`
}

// FunctionWorkflowRunStatus is what a function reads about a workflow run it
// started with start(), at GET
// http://api.svc.gregale:10081/v1/workflow-runs/{id} (ADR-20261113120824 §3).
type FunctionWorkflowRunStatus struct {
	ID     string          `json:"id"`
	Status string          `json:"status"`
	Done   bool            `json:"done"`
	Output json.RawMessage `json:"output,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// FunctionMapRequest enqueues one function call per input, at POST
// http://api.svc.gregale:10081/v1/function-maps/{function}?path=/
// (ADR-20261225120000), where {function} is a name the calling function may
// call. Key names this batch: sending the same batch again under the same key
// answers with the invocations the first request made, so a caller whose
// connection broke can repeat it.
type FunctionMapRequest struct {
	Key    string            `json:"key,omitempty"`
	Inputs []json.RawMessage `json:"inputs"`
}

// FunctionMapResponse names the invocation of each admitted input, in order.
// Refused says why inputs[len(InvocationIDs)] was not admitted; the inputs
// after it were not tried.
type FunctionMapResponse struct {
	InvocationIDs []string `json:"invocation_ids"`
	Refused       *Problem `json:"refused,omitempty"`
}

// FunctionResultsRequest asks which of the invocations a function sent have
// finished, at POST http://api.svc.gregale:10081/v1/invocations/results.
type FunctionResultsRequest struct {
	InvocationIDs []string `json:"invocation_ids"`
}

// FunctionResultsResponse holds only finished invocations. Missing lists the
// ids this function never sent, or whose retention has passed; an id in
// neither list is still running, or finished but did not fit this answer.
type FunctionResultsResponse struct {
	Results []FunctionInvocationStatus `json:"results"`
	Missing []string                   `json:"missing,omitempty"`
}
