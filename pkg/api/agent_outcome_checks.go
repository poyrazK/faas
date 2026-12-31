package api

import (
	"encoding/json"
	"time"
)

// Outcome checks (ADR-20261225110748): what must be true after a run for it
// to succeed. Only an agent declared in gregale.yaml has them.

// AgentOutcomeCheck is one check of an agent version. Exactly one of SQL,
// Object and HTTP is set.
type AgentOutcomeCheck struct {
	Name string `json:"name"`
	// Advisory reports the check without changing how the run ends.
	Advisory bool `json:"advisory,omitempty"`
	// WithinSec is how long after the agent finished the check may take to
	// hold.
	WithinSec int                      `json:"within_sec"`
	SQL       *AgentOutcomeSQLCheck    `json:"sql,omitempty"`
	Object    *AgentOutcomeObjectCheck `json:"object,omitempty"`
	HTTP      *AgentOutcomeHTTPCheck   `json:"http,omitempty"`
}

// Kind is the kind of the check; "" when it sets none.
func (c AgentOutcomeCheck) Kind() string {
	switch {
	case c.SQL != nil:
		return AgentOutcomeCheckSQL
	case c.Object != nil:
		return AgentOutcomeCheckObject
	case c.HTTP != nil:
		return AgentOutcomeCheckHTTP
	}
	return ""
}

// AgentOutcomeSQLCheck is one read-only statement against a database bound to
// the agent's app. Params are the statement's $1, $2, ... and the only place
// that may use a value of the run, such as {{run.id}} or {{inputs.date}}.
type AgentOutcomeSQLCheck struct {
	Database string                `json:"database"`
	Query    string                `json:"query"`
	Params   []string              `json:"params,omitempty"`
	Expect   AgentOutcomeSQLExpect `json:"expect"`
}

// AgentOutcomeSQLExpect asserts on the result, as a verification contract's
// SQL check does. Value is the first column of the first row in PostgreSQL's
// text form; Null asserts that it is NULL.
type AgentOutcomeSQLExpect struct {
	Rows  *int    `json:"rows,omitempty"`
	Value *string `json:"value,omitempty"`
	Null  bool    `json:"null,omitempty"`
}

// AgentOutcomeObjectCheck requires an object in one of the app's buckets,
// written after the run started unless AnyAge is set. Key may use values of
// the run.
type AgentOutcomeObjectCheck struct {
	Bucket   string `json:"bucket"`
	Key      string `json:"key"`
	MinBytes int64  `json:"min_bytes,omitempty"`
	AnyAge   bool   `json:"any_age,omitempty"`
}

// AgentOutcomeHTTPCheck is one GET or HEAD request to the app's released
// deployment. Path may use values of the run.
type AgentOutcomeHTTPCheck struct {
	Method string                 `json:"method,omitempty"`
	Path   string                 `json:"path"`
	Expect AgentOutcomeHTTPExpect `json:"expect,omitzero"`
}

// AgentOutcomeHTTPExpect asserts on the response, as a verification
// contract's HTTP check does. Without Status the response must be 2xx. JSON
// maps an RFC 6901 pointer to the value the response holds there.
type AgentOutcomeHTTPExpect struct {
	Status       []int                      `json:"status,omitempty"`
	Headers      map[string]string          `json:"headers,omitempty"`
	BodyContains []string                   `json:"body_contains,omitempty"`
	JSON         map[string]json.RawMessage `json:"json,omitempty"`
}

// Kinds of an outcome check. The database's CHECK on
// agent_run_outcome_checks.kind lists the same ones.
const (
	AgentOutcomeCheckSQL    = "sql"
	AgentOutcomeCheckObject = "object"
	AgentOutcomeCheckHTTP   = "http"
)

// States of a run's outcome check. The database's CHECK on
// agent_run_outcome_checks.state lists the same ones.
const (
	AgentOutcomeCheckPending     = "pending"
	AgentOutcomeCheckPassed      = "passed"
	AgentOutcomeCheckFailed      = "failed"
	AgentOutcomeCheckUnavailable = "unavailable"
	AgentOutcomeCheckSkipped     = "skipped"
	AgentOutcomeCheckCancelled   = "cancelled"
)

// Why a run skips its version's checks. The first five are decided when the
// run is admitted, and the database's CHECK on agent_runs.outcome_checks_skip
// lists them.
const (
	AgentOutcomeSkipDevRun         = "dev_run"
	AgentOutcomeSkipReleaseTest    = "release_test"
	AgentOutcomeSkipConversation   = "conversation"
	AgentOutcomeSkipCommentRequest = "comment_request"
	AgentOutcomeSkipNotReleased    = "not_released"
	AgentOutcomeSkipChecksOff      = "checks_off"
)

// Codes of a check that did not pass.
const (
	// AgentOutcomeCodeNotMet: the check did not hold before its time was up.
	AgentOutcomeCodeNotMet = "not_met"
	// AgentOutcomeCodeQueryRefused: PostgreSQL refused the statement.
	AgentOutcomeCodeQueryRefused = "query_refused"
	// AgentOutcomeCodeDatabaseNotFound: the app has no such database.
	AgentOutcomeCodeDatabaseNotFound = "database_not_found"
	// AgentOutcomeCodeBucketNotFound: the app has no such bucket.
	AgentOutcomeCodeBucketNotFound = "bucket_not_found"
	// AgentOutcomeCodeAppNotPublic: the app is internal, so it has no URL.
	AgentOutcomeCodeAppNotPublic = "app_not_public"
	// AgentOutcomeCodeAnsweredByRule: one of the app's own rules answered an
	// HTTP check in the gateway, so the app was not asked.
	AgentOutcomeCodeAnsweredByRule = "answered_by_rule"
	// AgentOutcomeCodeValueInvalid: the check names an input or result field
	// that is missing, too long, not text, a number or a boolean, or that
	// would leave its place in a path or an object key.
	AgentOutcomeCodeValueInvalid = "value_invalid"
	// AgentOutcomeCodeUnavailable: Gregale could not run the check.
	AgentOutcomeCodeUnavailable = "check_unavailable"
)

// Outcome codes of a run that its checks ended.
const (
	// AgentOutcomeCheckFailedCode: a required check did not hold.
	AgentOutcomeCheckFailedCode = "outcome_check_failed"
	// AgentOutcomeCheckUnavailableCode: Gregale could not run a required
	// check. It is a platform fault, so nobody pays for the run.
	AgentOutcomeCheckUnavailableCode = "outcome_check_unavailable"
)

// AgentRunOutcomeCheck reports one outcome check of a run. Outcome says why a
// check did not pass or was skipped; it holds numbers, booleans and status
// codes, never other row values or response text.
type AgentRunOutcomeCheck struct {
	Name       string           `json:"name"`
	State      string           `json:"state"`
	Advisory   bool             `json:"advisory,omitempty"`
	Attempts   int              `json:"attempts"`
	Outcome    *AgentRunOutcome `json:"outcome,omitempty"`
	FinishedAt *time.Time       `json:"finished_at,omitempty"`
}
