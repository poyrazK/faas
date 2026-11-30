package api

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var postgresRestoreDrillTable = regexp.MustCompile(`^[a-z_][a-z_0-9]{0,62}\.[a-z_][a-z_0-9]{0,62}$`)

// ValidManagedPostgresRestoreDrillTable allows an optional unquoted schema.table name.
func ValidManagedPostgresRestoreDrillTable(table string) bool {
	return table == "" || postgresRestoreDrillTable.MatchString(table)
}

// StartManagedPostgresRestoreDrillRequest reserves an attempt with a caller-supplied run ID.
type StartManagedPostgresRestoreDrillRequest struct {
	RunID       string    `json:"run_id"`
	PointInTime time.Time `json:"point_in_time"`
	ExpectTable string    `json:"expect_table,omitempty"`
}

// ManagedPostgresRestoreDrillRun records a bounded SQL check of a temporary copy.
type ManagedPostgresRestoreDrillRun struct {
	RunID                string     `json:"run_id"`
	SourceDatabaseID     string     `json:"source_database_id"`
	PointInTime          time.Time  `json:"point_in_time"`
	ExpectTable          string     `json:"expect_table,omitempty"`
	Status               string     `json:"status"`
	Step                 string     `json:"step"`
	Code                 string     `json:"code,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
	ExpiresAt            time.Time  `json:"expires_at"`
	CheckedAt            *time.Time `json:"checked_at,omitempty"`
	CleanedAt            *time.Time `json:"cleaned_at,omitempty"`
	TimeToCheckMS        *int64     `json:"time_to_check_ms,omitempty"`
	MatchesCurrentSource *bool      `json:"matches_current_source,omitempty"`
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

// ManagedPostgresRestoreDrillCheck is a freshness verdict for the latest
// attempt on the current source data identity.
type ManagedPostgresRestoreDrillCheck struct {
	SourceDatabaseID      string                          `json:"source_database_id"`
	Passed                bool                            `json:"passed"`
	Status                string                          `json:"status"`
	Code                  string                          `json:"code"`
	Detail                string                          `json:"detail"`
	EvaluatedAt           time.Time                       `json:"evaluated_at"`
	MaxAgeSeconds         float64                         `json:"max_age_seconds"`
	CheckAgeSeconds       *float64                        `json:"check_age_seconds,omitempty"`
	LastSuccessAgeSeconds *float64                        `json:"last_success_age_seconds,omitempty"`
	LatestAttempt         *ManagedPostgresRestoreDrillRun `json:"latest_attempt,omitempty"`
	LastSuccess           *ManagedPostgresRestoreDrillRun `json:"last_success,omitempty"`
}

// ManagedPostgresRestoreDrillPlanRequest selects an optional restore point and table check.
type ManagedPostgresRestoreDrillPlanRequest struct {
	PointInTime time.Time
	ExpectTable string
}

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
	SourceDatabaseID string                                     `json:"source_database_id"`
	Status           string                                     `json:"status"`
	Code             string                                     `json:"code"`
	Detail           string                                     `json:"detail"`
	EvaluatedAt      time.Time                                  `json:"evaluated_at"`
	RestoreReadiness *ManagedPostgresRestoreReadiness           `json:"restore_readiness,omitempty"`
	PointInTime      *time.Time                                 `json:"point_in_time,omitempty"`
	ExpectTable      string                                     `json:"expect_table,omitempty"`
	BranchCapacity   *ManagedPostgresRestoreDrillBranchCapacity `json:"branch_capacity,omitempty"`
	CopyTTLSeconds   int64                                      `json:"copy_ttl_seconds"`
	Billing          string                                     `json:"billing"`
	NextAction       string                                     `json:"next_action"`
	CommandArgs      []string                                   `json:"command_args,omitempty"`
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
	err := c.do(ctx, "POST", managedPostgresRestoreDrillPath(organization, databaseID), req, &out)
	return out, err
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
	var out ManagedPostgresRestoreDrillCheck
	params := url.Values{"max_age": {maxAge.String()}}
	err := c.do(ctx, "GET", managedPostgresRestoreDrillPath(organization, databaseID)+"/check?"+params.Encode(), nil, &out)
	if err != nil {
		return out, err
	}
	if !strings.EqualFold(out.SourceDatabaseID, databaseID) || out.MaxAgeSeconds != maxAge.Seconds() ||
		out.Passed != (out.Status == "passed") || out.Code == "" || out.EvaluatedAt.IsZero() ||
		out.LatestAttempt != nil && !strings.EqualFold(out.LatestAttempt.SourceDatabaseID, databaseID) ||
		out.LastSuccess != nil && !strings.EqualFold(out.LastSuccess.SourceDatabaseID, databaseID) {
		return ManagedPostgresRestoreDrillCheck{}, ErrValidation("restore drill check response did not match the requested database or age limit")
	}
	return out, nil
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
		out.Status == "ready" && (out.PointInTime == nil || len(out.CommandArgs) < 2 || out.CommandArgs[0] != "gregale") ||
		out.Status != "ready" && len(out.CommandArgs) != 0 {
		return ManagedPostgresRestoreDrillPlan{}, ErrValidation("restore drill plan response did not match the requested database or inputs")
	}
	return out, nil
}
