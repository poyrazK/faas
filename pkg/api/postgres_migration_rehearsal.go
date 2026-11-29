package api

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// A rehearsal can wait for a worker before its execution deadline starts.
const (
	PostgresMigrationRehearsalQueueTTL     = time.Hour
	PostgresMigrationRehearsalExecutionTTL = 15 * time.Minute
)

// PostgresMigrationRehearsalRequest is the SQL-only managed rehearsal pilot.
// AttemptID is supplied by the caller so a lost admission response is safe to retry.
type PostgresMigrationRehearsalRequest struct {
	AttemptID        string   `json:"attempt_id"`
	SourceDatabaseID string   `json:"source_database_id"`
	BaseSHA          string   `json:"base_sha"`
	HeadSHA          string   `json:"head_sha"`
	BaseMigrations   []string `json:"base_migrations"`
	FixtureSQL       string   `json:"fixture_sql"`
	HeadMigrations   []string `json:"head_migrations"`
	BaseSmokeSQL     string   `json:"base_smoke_sql"`
	HeadSmokeSQL     string   `json:"head_smoke_sql"`
}

type PostgresMigrationSmoke struct {
	Status   string `json:"status"`
	Code     string `json:"code,omitempty"`
	SQLState string `json:"sqlstate,omitempty"`
}

// PostgresMigrationRehearsal contains no statements, query results or credentials.
type PostgresMigrationRehearsal struct {
	RunID            string                  `json:"run_id"`
	AppID            string                  `json:"app_id"`
	SourceDatabaseID string                  `json:"source_database_id"`
	DatabaseID       string                  `json:"database_id"`
	BaseSHA          string                  `json:"base_sha"`
	HeadSHA          string                  `json:"head_sha"`
	Status           string                  `json:"status"`
	Step             string                  `json:"step"`
	Code             string                  `json:"code,omitempty"`
	SQLState         string                  `json:"sqlstate,omitempty"`
	BaseSmoke        *PostgresMigrationSmoke `json:"base_smoke,omitempty"`
	HeadSmoke        *PostgresMigrationSmoke `json:"head_smoke,omitempty"`
	CreatedAt        time.Time               `json:"created_at"`
	ExpiresAt        time.Time               `json:"expires_at"`
	CleanedAt        *time.Time              `json:"cleaned_at,omitempty"`
}

func (c *Client) StartPostgresMigrationRehearsal(ctx context.Context, app string, req PostgresMigrationRehearsalRequest) (PostgresMigrationRehearsal, error) {
	var out PostgresMigrationRehearsal
	err := c.do(ctx, "POST", "/v1/apps/"+url.PathEscape(app)+"/postgres/rehearsals", req, &out)
	return out, err
}

func (c *Client) GetPostgresMigrationRehearsal(ctx context.Context, app, runID string) (PostgresMigrationRehearsal, error) {
	var out PostgresMigrationRehearsal
	err := c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(app)+"/postgres/rehearsals/"+url.PathEscape(runID), nil, &out)
	return out, err
}

// PostgresMigrationPullRequest is the verified current commit-pair projection.
// Run is included only when the current pair has matching managed evidence.
type PostgresMigrationPullRequest struct {
	App     string                      `json:"app"`
	PR      int64                       `json:"pr"`
	BaseSHA string                      `json:"base_sha,omitempty"`
	HeadSHA string                      `json:"head_sha,omitempty"`
	Status  string                      `json:"status"`
	Code    string                      `json:"code,omitempty"`
	Run     *PostgresMigrationRehearsal `json:"run,omitempty"`
}

func (r PostgresMigrationPullRequest) Matches(app string, pr int64, baseSHA, headSHA string) bool {
	return r.App == app && r.PR == pr && (baseSHA == "" || r.BaseSHA == baseSHA && r.HeadSHA == headSHA) &&
		(r.Run == nil || r.Run.BaseSHA == r.BaseSHA && r.Run.HeadSHA == r.HeadSHA)
}

func (c *Client) GetPostgresMigrationPullRequest(ctx context.Context, app string, pr int64) (PostgresMigrationPullRequest, error) {
	var out PostgresMigrationPullRequest
	err := c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(app)+"/postgres/rehearsals/pull-requests/"+strconv.FormatInt(pr, 10), nil, &out)
	return out, err
}
