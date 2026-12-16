package api

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

var postgresRestoreDrillTable = regexp.MustCompile(`^[a-z_][a-z_0-9]{0,62}\.[a-z_][a-z_0-9]{0,62}$`)

// ValidManagedPostgresRestoreDrillTable allows an optional unquoted schema.table name.
func ValidManagedPostgresRestoreDrillTable(table string) bool {
	return table == "" || postgresRestoreDrillTable.MatchString(table)
}

const (
	ManagedPostgresRestoreDrillMaxChecks     = 4
	ManagedPostgresRestoreDrillMaxCheckBytes = 8192
	RestoreDrillRowExists                    = "row_exists"
	RestoreDrillRowAbsent                    = "row_absent"
)

var (
	postgresRestoreDrillCheckName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	postgresRestoreDrillColumn    = regexp.MustCompile(`^[a-z_][a-z_0-9]{0,62}$`)
)

// ManagedPostgresRestoreDrillRowCheck tests one exact key on the drill copy.
type ManagedPostgresRestoreDrillRowCheck struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Table     string `json:"table"`
	KeyColumn string `json:"key_column"`
	KeyValue  string `json:"key_value"`
}

// ManagedPostgresRestoreDrillRowCheckResult exposes the named verdict without
// including the input key or any database data.
type ManagedPostgresRestoreDrillRowCheckResult struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Code   string `json:"code"`
}

func ValidateManagedPostgresRestoreDrillChecks(checks []ManagedPostgresRestoreDrillRowCheck) error {
	if len(checks) > ManagedPostgresRestoreDrillMaxChecks {
		return ErrValidation("a restore drill accepts up to four row checks")
	}
	names := make(map[string]bool, len(checks))
	for _, check := range checks {
		if !postgresRestoreDrillCheckName.MatchString(check.Name) || names[check.Name] {
			return ErrValidation("each restore drill check must have a unique lowercase name")
		}
		names[check.Name] = true
		if check.Kind != RestoreDrillRowExists && check.Kind != RestoreDrillRowAbsent {
			return ErrValidation("restore drill check kind must be row_exists or row_absent")
		}
		if check.Table == "" || !ValidManagedPostgresRestoreDrillTable(check.Table) || !postgresRestoreDrillColumn.MatchString(check.KeyColumn) {
			return ErrValidation("restore drill checks require an unquoted schema.table and key column")
		}
		if len(check.KeyValue) == 0 || len(check.KeyValue) > 256 || !utf8.ValidString(check.KeyValue) || strings.ContainsRune(check.KeyValue, 0) {
			return ErrValidation("restore drill check key_value must be a string from 1 to 256 UTF-8 bytes without NUL")
		}
	}
	return nil
}

// StartManagedPostgresRestoreDrillRequest reserves an attempt with a caller-supplied run ID.
type StartManagedPostgresRestoreDrillRequest struct {
	RunID       string                                `json:"run_id"`
	PointInTime time.Time                             `json:"point_in_time"`
	ExpectTable string                                `json:"expect_table,omitempty"`
	Checks      []ManagedPostgresRestoreDrillRowCheck `json:"checks,omitempty"`
}

// ManagedPostgresRestoreDrillRun records a bounded SQL check of a temporary copy.
type ManagedPostgresRestoreDrillRun struct {
	RunID                string                                      `json:"run_id"`
	SourceDatabaseID     string                                      `json:"source_database_id"`
	PointInTime          time.Time                                   `json:"point_in_time"`
	ExpectTable          string                                      `json:"expect_table,omitempty"`
	Status               string                                      `json:"status"`
	Step                 string                                      `json:"step"`
	Code                 string                                      `json:"code,omitempty"`
	CreatedAt            time.Time                                   `json:"created_at"`
	ExpiresAt            time.Time                                   `json:"expires_at"`
	CheckedAt            *time.Time                                  `json:"checked_at,omitempty"`
	CleanedAt            *time.Time                                  `json:"cleaned_at,omitempty"`
	TimeToCheckMS        *int64                                      `json:"time_to_check_ms,omitempty"`
	MatchesCurrentSource *bool                                       `json:"matches_current_source,omitempty"`
	CheckResults         []ManagedPostgresRestoreDrillRowCheckResult `json:"check_results,omitempty"`
	ScheduleRevision     string                                      `json:"schedule_revision,omitempty"`
}

// RestoreDrillRowChecksConsistent reports whether the row verdicts support the
// run's status. Runs without row checks and runs that have yet to pass are valid.
func (r ManagedPostgresRestoreDrillRun) RestoreDrillRowChecksConsistent() bool {
	if r.Status != "passed" {
		return true
	}
	return !slices.ContainsFunc(r.CheckResults, func(check ManagedPostgresRestoreDrillRowCheckResult) bool {
		return check.Status != "passed"
	})
}

const (
	ManagedPostgresRestoreDrillDefaultLimit = 20
	ManagedPostgresRestoreDrillMaxLimit     = 100
)

type ManagedPostgresRestoreDrillList struct {
	SourceDatabaseID string                           `json:"source_database_id"`
	Items            []ManagedPostgresRestoreDrillRun `json:"items"`
	NextCursor       string                           `json:"next_cursor,omitempty"`
}

// ManagedPostgresRestoreDrillCheckOptions selects the evidence a freshness check requires.
type ManagedPostgresRestoreDrillCheckOptions struct {
	RequireScheduledChecks bool
}

// ManagedPostgresRestoreDrillCheck is a freshness verdict for the latest
// attempt on the current source data identity.
type ManagedPostgresRestoreDrillCheck struct {
	SourceDatabaseID       string                          `json:"source_database_id"`
	Passed                 bool                            `json:"passed"`
	Status                 string                          `json:"status"`
	Code                   string                          `json:"code"`
	Detail                 string                          `json:"detail"`
	EvaluatedAt            time.Time                       `json:"evaluated_at"`
	MaxAgeSeconds          float64                         `json:"max_age_seconds"`
	RequireScheduledChecks bool                            `json:"require_scheduled_checks,omitempty"`
	ScheduleRevision       string                          `json:"schedule_revision,omitempty"`
	CheckAgeSeconds        *float64                        `json:"check_age_seconds,omitempty"`
	LastSuccessAgeSeconds  *float64                        `json:"last_success_age_seconds,omitempty"`
	LatestAttempt          *ManagedPostgresRestoreDrillRun `json:"latest_attempt,omitempty"`
	LastSuccess            *ManagedPostgresRestoreDrillRun `json:"last_success,omitempty"`
	RunNowCommandArgs      []string                        `json:"run_now_command_args,omitempty"`
}

// ManagedPostgresRestoreDrillPinnedCheck is a client verdict on one reviewed revision.
// An empty observed revision means the server did not identify a revision with row checks.
type ManagedPostgresRestoreDrillPinnedCheck struct {
	ManagedPostgresRestoreDrillCheck
	ExpectedScheduleRevision string  `json:"expected_schedule_revision,omitempty"`
	ObservedScheduleRevision *string `json:"observed_schedule_revision,omitempty"`
}

func ValidateManagedPostgresRestoreDrillCheckRevision(revision string, requireScheduledChecks bool) error {
	if revision == "" {
		return nil
	}
	if !requireScheduledChecks {
		return ErrValidation("an expected schedule revision requires scheduled row checks")
	}
	if id, err := uuid.Parse(revision); err != nil || id == uuid.Nil || id.String() != revision {
		return ErrValidation("the expected schedule revision must be a canonical UUID")
	}
	return nil
}

// WithExpectedScheduleRevision applies the pin to the same response that supplied
// freshness evidence, avoiding a separate read of the active configuration.
func (c ManagedPostgresRestoreDrillCheck) WithExpectedScheduleRevision(revision string) ManagedPostgresRestoreDrillPinnedCheck {
	result := ManagedPostgresRestoreDrillPinnedCheck{ManagedPostgresRestoreDrillCheck: c, ExpectedScheduleRevision: revision}
	if revision == "" {
		return result
	}
	result.ObservedScheduleRevision = &c.ScheduleRevision
	if c.ScheduleRevision == revision || (c.ScheduleRevision == "" && c.Status == "unavailable") {
		return result
	}
	result.Passed, result.Status, result.Code = false, "blocked", "restore_drill_schedule_revision_changed"
	result.Detail = "The freshness check evaluated a different schedule revision. Review the current schedule."
	if c.ScheduleRevision == "" {
		result.Detail = "The freshness check returned no active schedule revision with row checks. Review the schedule status."
	}
	result.LatestAttempt, result.LastSuccess, result.RunNowCommandArgs = nil, nil, nil
	result.CheckAgeSeconds, result.LastSuccessAgeSeconds = nil, nil
	return result
}

// ScheduledRunNowArgs pins a suggested run to the schedule revision evaluated here.
func (c ManagedPostgresRestoreDrillCheck) ScheduledRunNowArgs(organization string) []string {
	if !c.RequireScheduledChecks || c.ScheduleRevision == "" || (c.Status != "missing" && c.Status != "stale") {
		return nil
	}
	args := []string{"gregale"}
	if organization != "" {
		args = append(args, "--org", organization)
	}
	return append(args, "postgres", "drill", "schedule", "run-now", c.SourceDatabaseID,
		"--schedule-revision", c.ScheduleRevision, "--wait", "--json")
}

// ManagedPostgresRestoreDrillPlanRequest selects an optional restore point and table check.
type ManagedPostgresRestoreDrillPlanRequest struct {
	PointInTime  time.Time
	ExpectTable  string
	AppRehearsal bool
}

// RestoreRehearsalPolicyCandidate identifies a point selected from the configured
// retention window. Restoring the rehearsal copy still has to prove recoverability.
const RestoreRehearsalPolicyCandidate = "rehearsal_restore_policy_candidate"

func ParseManagedPostgresRestoreDrillPlanRequest(point, table string) (ManagedPostgresRestoreDrillPlanRequest, error) {
	req := ManagedPostgresRestoreDrillPlanRequest{ExpectTable: table}
	if !ValidManagedPostgresRestoreDrillTable(table) {
		return req, ErrValidation("expect_table must be an unquoted schema.table name")
	}
	if point != "" {
		at, err := time.Parse(time.RFC3339Nano, point)
		at = at.UTC().Truncate(time.Microsecond)
		if err != nil || at.IsZero() {
			return req, ErrValidation("point_in_time must be an RFC3339 timestamp")
		}
		req.PointInTime = at
	}
	return req, nil
}

type ManagedPostgresRestoreDrillBranchCapacity struct {
	Limit     int   `json:"limit"`
	Used      int64 `json:"used"`
	Available int64 `json:"available"`
}

// ManagedPostgresRestoreDrillPlan assesses a possible drill without reserving a copy.
type ManagedPostgresRestoreDrillPlan struct {
	SourceDatabaseID        string                                     `json:"source_database_id"`
	Status                  string                                     `json:"status"`
	Code                    string                                     `json:"code"`
	Detail                  string                                     `json:"detail"`
	EvaluatedAt             time.Time                                  `json:"evaluated_at"`
	RestoreReadiness        *ManagedPostgresRestoreReadiness           `json:"restore_readiness,omitempty"`
	PointInTime             *time.Time                                 `json:"point_in_time,omitempty"`
	ExpectTable             string                                     `json:"expect_table,omitempty"`
	BranchCapacity          *ManagedPostgresRestoreDrillBranchCapacity `json:"branch_capacity,omitempty"`
	CopyTTLSeconds          int64                                      `json:"copy_ttl_seconds"`
	Billing                 string                                     `json:"billing"`
	NextAction              string                                     `json:"next_action"`
	CommandArgs             []string                                   `json:"command_args,omitempty"`
	VerificationCommandArgs []string                                   `json:"verification_command_args,omitempty"`
}

// CanVerifyPolicyPoint reports that the suggested point can be tested by
// an explicitly started drill even though the provider has not confirmed it.
func (p ManagedPostgresRestoreDrillPlan) CanVerifyPolicyPoint() bool {
	return p.Status == "unknown" && p.Code == "restore_history_bounds_unverified" &&
		p.NextAction == "verify_restore_point" && p.PointInTime != nil && !p.PointInTime.IsZero()
}

// StartCommandArgs pins the source, chosen point, table and reusable run ID.
func (p ManagedPostgresRestoreDrillPlan) StartCommandArgs(organization, runID string) []string {
	if p.PointInTime == nil {
		return nil
	}
	args := []string{"gregale"}
	if organization != "" {
		args = append(args, "--org", organization)
	}
	args = append(args, "postgres", "restore-drill-run", p.SourceDatabaseID, "--point-in-time", p.PointInTime.Format(time.RFC3339Nano))
	if p.ExpectTable != "" {
		args = append(args, "--expect-table", p.ExpectTable)
	}
	return append(args, "--run-id", runID, "--wait", "--json")
}

func (p ManagedPostgresRestoreDrillPlan) validVerificationCommand(organization string) bool {
	args := p.VerificationCommandArgs
	if len(args) == 0 {
		return true
	}
	if !p.CanVerifyPolicyPoint() || len(args) < 4 {
		return false
	}
	if len(args) > 2 && args[1] == "--org" {
		// The unqualified database route can also resolve a company database.
		slug := args[2]
		if ValidateOrgSlug(slug) != "" || organization != "" && !strings.EqualFold(organization, slug) {
			return false
		}
		organization = slug
	}
	runID := args[len(args)-3]
	id, err := uuid.Parse(runID)
	return err == nil && id != uuid.Nil && id.String() == runID && slices.Equal(args, p.StartCommandArgs(organization, runID))
}

// ParseManagedPostgresRestoreDrillMaxAge accepts a positive duration or
// whole days, each fixed at 24 hours.
func ParseManagedPostgresRestoreDrillMaxAge(raw string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(raw, "d"); ok {
		const day = 24 * time.Hour
		if n, err := strconv.ParseInt(days, 10, 64); err == nil && n > 0 && n <= int64(time.Duration(1<<63-1)/day) {
			return time.Duration(n) * day, nil
		}
	} else if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d, nil
	}
	return 0, ErrValidation("max_age must be a positive duration such as 24h or 7d")
}

func managedPostgresRestoreDrillPath(organization, databaseID string) string {
	prefix := "/v1/postgres/databases/"
	if organization != "" {
		prefix = "/v1/orgs/" + url.PathEscape(organization) + "/postgres/databases/"
	}
	return prefix + url.PathEscape(databaseID) + "/restore-drill-runs"
}

func (c *Client) StartManagedPostgresRestoreDrillRun(ctx context.Context, organization, databaseID string, req StartManagedPostgresRestoreDrillRequest) (ManagedPostgresRestoreDrillRun, error) {
	var out ManagedPostgresRestoreDrillRun
	if err := ValidateManagedPostgresRestoreDrillChecks(req.Checks); err != nil {
		return out, err
	}
	if err := c.do(ctx, "POST", managedPostgresRestoreDrillPath(organization, databaseID), req, &out); err != nil {
		return out, err
	}
	if !slices.EqualFunc(req.Checks, out.CheckResults, func(check ManagedPostgresRestoreDrillRowCheck, result ManagedPostgresRestoreDrillRowCheckResult) bool {
		return check.Name == result.Name
	}) || !out.RestoreDrillRowChecksConsistent() {
		return out, ErrValidation("the drill receipt did not confirm the submitted row checks")
	}
	return out, nil
}

func (c *Client) GetManagedPostgresRestoreDrillRun(ctx context.Context, organization, databaseID, runID string) (ManagedPostgresRestoreDrillRun, error) {
	var out ManagedPostgresRestoreDrillRun
	err := c.do(ctx, "GET", managedPostgresRestoreDrillPath(organization, databaseID)+"/"+url.PathEscape(runID), nil, &out)
	return out, err
}

func (c *Client) ListManagedPostgresRestoreDrills(ctx context.Context, organization, databaseID string, limit int, cursor string) (ManagedPostgresRestoreDrillList, error) {
	path := managedPostgresRestoreDrillPath(organization, databaseID)
	params := url.Values{}
	if limit != 0 {
		params.Set("limit", strconv.Itoa(limit))
	}
	if cursor != "" {
		params.Set("cursor", cursor)
	}
	if len(params) != 0 {
		path += "?" + params.Encode()
	}
	var out ManagedPostgresRestoreDrillList
	err := c.do(ctx, "GET", path, nil, &out)
	return out, err
}

func (c *Client) GetManagedPostgresRestoreDrillCheck(ctx context.Context, organization, databaseID string, maxAge time.Duration) (ManagedPostgresRestoreDrillCheck, error) {
	return c.GetManagedPostgresRestoreDrillCheckWithOptions(ctx, organization, databaseID, maxAge, ManagedPostgresRestoreDrillCheckOptions{})
}

func (c *Client) GetManagedPostgresRestoreDrillCheckWithOptions(ctx context.Context, organization, databaseID string, maxAge time.Duration, options ManagedPostgresRestoreDrillCheckOptions) (ManagedPostgresRestoreDrillCheck, error) {
	var out ManagedPostgresRestoreDrillCheck
	params := url.Values{"max_age": {maxAge.String()}}
	if options.RequireScheduledChecks {
		params.Set("require_scheduled_checks", "true")
	}
	err := c.do(ctx, "GET", managedPostgresRestoreDrillPath(organization, databaseID)+"/check?"+params.Encode(), nil, &out)
	if err != nil {
		return out, err
	}
	if out.RequireScheduledChecks != options.RequireScheduledChecks {
		return ManagedPostgresRestoreDrillCheck{}, ErrValidation("restore drill check response did not confirm the requested evidence mode")
	}
	if !strings.EqualFold(out.SourceDatabaseID, databaseID) || out.MaxAgeSeconds != maxAge.Seconds() ||
		out.Passed != (out.Status == "passed") || out.Code == "" || out.EvaluatedAt.IsZero() ||
		out.LatestAttempt != nil && !strings.EqualFold(out.LatestAttempt.SourceDatabaseID, databaseID) ||
		out.LastSuccess != nil && !strings.EqualFold(out.LastSuccess.SourceDatabaseID, databaseID) {
		return ManagedPostgresRestoreDrillCheck{}, ErrValidation("restore drill check response did not match the requested database or age limit")
	}
	if options.RequireScheduledChecks && (out.LatestAttempt != nil && !out.hasScheduledRun(out.LatestAttempt) ||
		out.LastSuccess != nil && !out.hasScheduledRun(out.LastSuccess) ||
		out.Passed && (out.LatestAttempt == nil || out.LatestAttempt.Status != "passed")) {
		return ManagedPostgresRestoreDrillCheck{}, ErrValidation("restore drill check did not confirm scheduled row evidence")
	}
	return out, nil
}

func (c ManagedPostgresRestoreDrillCheck) hasScheduledRun(run *ManagedPostgresRestoreDrillRun) bool {
	return c.ScheduleRevision != "" && run.ScheduleRevision == c.ScheduleRevision &&
		len(run.CheckResults) != 0 && run.RestoreDrillRowChecksConsistent()
}

func (c *Client) PlanManagedPostgresRestoreDrill(ctx context.Context, organization, databaseID string, req ManagedPostgresRestoreDrillPlanRequest) (ManagedPostgresRestoreDrillPlan, error) {
	var out ManagedPostgresRestoreDrillPlan
	path := managedPostgresRestoreDrillPath(organization, databaseID) + "/plan"
	params := url.Values{}
	if !req.PointInTime.IsZero() {
		params.Set("point_in_time", req.PointInTime.Format(time.RFC3339Nano))
	}
	if req.ExpectTable != "" {
		params.Set("expect_table", req.ExpectTable)
	}
	if req.AppRehearsal {
		params.Set("app_rehearsal", "true")
	}
	if len(params) != 0 {
		path += "?" + params.Encode()
	}
	if err := c.do(ctx, "GET", path, nil, &out); err != nil {
		return out, err
	}
	if !strings.EqualFold(out.SourceDatabaseID, databaseID) || out.EvaluatedAt.IsZero() || out.ExpectTable != req.ExpectTable ||
		out.Code == "" || out.NextAction == "" || out.CopyTTLSeconds <= 0 || out.Billing != "standard_branch_usage" ||
		out.Status != "ready" && out.Status != "blocked" && out.Status != "unknown" ||
		out.PointInTime != nil && !req.PointInTime.IsZero() && !out.PointInTime.Equal(req.PointInTime.Truncate(time.Microsecond)) ||
		out.Status == "ready" && (out.PointInTime == nil || !req.AppRehearsal && (len(out.CommandArgs) < 2 || out.CommandArgs[0] != "gregale")) ||
		out.Status != "ready" && len(out.CommandArgs) != 0 || !out.validVerificationCommand(organization) ||
		req.AppRehearsal && (len(out.CommandArgs) != 0 || len(out.VerificationCommandArgs) != 0) {
		return ManagedPostgresRestoreDrillPlan{}, ErrValidation("restore drill plan response did not match the requested database or inputs")
	}
	return out, nil
}
