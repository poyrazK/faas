package api

import (
	"context"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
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
	RunID               string                  `json:"run_id"`
	AppID               string                  `json:"app_id"`
	SourceDatabaseID    string                  `json:"source_database_id"`
	DatabaseID          string                  `json:"database_id"`
	BaseSHA             string                  `json:"base_sha"`
	HeadSHA             string                  `json:"head_sha"`
	Status              string                  `json:"status"`
	Step                string                  `json:"step"`
	Code                string                  `json:"code,omitempty"`
	SQLState            string                  `json:"sqlstate,omitempty"`
	TestedPostgresMajor int16                   `json:"tested_postgres_major,omitempty"`
	BaseSmoke           *PostgresMigrationSmoke `json:"base_smoke,omitempty"`
	HeadSmoke           *PostgresMigrationSmoke `json:"head_smoke,omitempty"`
	CreatedAt           time.Time               `json:"created_at"`
	ExpiresAt           time.Time               `json:"expires_at"`
	CleanedAt           *time.Time              `json:"cleaned_at,omitempty"`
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
	App                 string                                `json:"app"`
	PR                  int64                                 `json:"pr"`
	BaseSHA             string                                `json:"base_sha,omitempty"`
	HeadSHA             string                                `json:"head_sha,omitempty"`
	AppRoot             string                                `json:"app_root,omitempty"`
	Status              string                                `json:"status"`
	Code                string                                `json:"code,omitempty"`
	Run                 *PostgresMigrationRehearsal           `json:"run,omitempty"`
	LockRisks           *[]PostgresMigrationLockRisk          `json:"lock_risks,omitempty"`
	LockRisksTruncated  bool                                  `json:"lock_risks_truncated,omitempty"`
	LockProbe           *PostgresMigrationLockProbe           `json:"lock_probe,omitempty"`
	TrafficSetup        *PostgresMigrationTrafficSetup        `json:"traffic_setup,omitempty"`
	Traffic             *PostgresMigrationTraffic             `json:"traffic,omitempty"`
	TrafficBudget       *PostgresMigrationTrafficBudget       `json:"traffic_budget,omitempty"`
	TrafficCoverage     *PostgresMigrationTrafficCoverage     `json:"traffic_coverage,omitempty"`
	TrafficWorkloads    []PostgresMigrationTrafficWorkload    `json:"traffic_workloads,omitempty"`
	WriterCompatibility *PostgresMigrationWriterCompatibility `json:"writer_compatibility,omitempty"`
}

const (
	PostgresMigrationIndexBuildBlocksWrites  = "index_build_blocks_writes"
	PostgresMigrationColumnTypeMayRewrite    = "column_type_change_may_rewrite"
	PostgresMigrationLockAnalysisUnavailable = "migration_lock_analysis_unavailable"
	MaxHostedPostgresMigrationLockRisks      = 50
)

const (
	PostgresMigrationContentionObserved   = "contention_observed"
	PostgresMigrationNoContentionObserved = "no_contention_observed"
	PostgresMigrationLockProbeSkipped     = "skipped"
	PostgresMigrationLockBudgetMS         = 1000
)

// PostgresMigrationLockProbe is advisory evidence from a synthetic writer.
type PostgresMigrationLockProbe struct {
	Outcome      string `json:"outcome"`
	Code         string `json:"code,omitempty"`
	Path         string `json:"path,omitempty"`
	Line         int    `json:"line,omitempty"`
	Schema       string `json:"schema,omitempty"`
	Table        string `json:"table,omitempty"`
	LockBudgetMS int    `json:"lock_budget_ms,omitempty"`
	NextAction   string `json:"next_action,omitempty"`
}

const (
	PostgresMigrationTrafficMeasured     = "measured"
	PostgresMigrationTrafficNotMeasured  = "not_measured"
	PostgresMigrationTrafficLockBudgetMS = 500
)

// PostgresMigrationTraffic compares one read and one write per phase.
// During samples are present only when they overlapped candidate execution.
type PostgresMigrationTraffic struct {
	Outcome      string                         `json:"outcome"`
	Code         string                         `json:"code,omitempty"`
	Path         string                         `json:"path,omitempty"`
	LockBudgetMS int                            `json:"lock_budget_ms"`
	Baseline     *PostgresMigrationTrafficPhase `json:"baseline,omitempty"`
	During       *PostgresMigrationTrafficPhase `json:"during,omitempty"`
}

type PostgresMigrationTrafficPhase struct {
	Read  *PostgresMigrationTrafficSample `json:"read,omitempty"`
	Write *PostgresMigrationTrafficSample `json:"write,omitempty"`
}

type PostgresMigrationTrafficSample struct {
	Status             string `json:"status"`
	DurationMS         int64  `json:"duration_ms"`
	SQLState           string `json:"sqlstate,omitempty"`
	LockWaitObserved   bool   `json:"lock_wait_observed"`
	BlockedByMigration bool   `json:"blocked_by_migration"`
}

type PostgresMigrationLockRisk struct {
	Code       string `json:"code"`
	Path       string `json:"path"`
	Line       int    `json:"line,omitempty"`
	Schema     string `json:"schema,omitempty"`
	Table      string `json:"table,omitempty"`
	NextAction string `json:"next_action"`
}

func ValidPostgresMigrationLockRiskPath(file string) bool {
	return len(file) <= 1024 && strings.HasSuffix(file, ".sql") && utf8.ValidString(file) &&
		!path.IsAbs(file) && !strings.HasPrefix(file, "../") && path.Clean(file) == file &&
		!strings.ContainsRune(file, '\\') && strings.IndexFunc(file, unicode.IsControl) < 0
}

func PostgresMigrationLockRiskAction(code string) string {
	switch code {
	case PostgresMigrationIndexBuildBlocksWrites:
		return "Use gregale postgres migration suggest to review a concurrent index build. The migration runner must execute it outside a transaction block."
	case PostgresMigrationColumnTypeMayRewrite:
		return "Use gregale postgres migration suggest to review a staged widening plan for a supported column. A type change may rewrite rows or rebuild indexes."
	case PostgresMigrationLockAnalysisUnavailable:
		return "Review this migration for lock risk and check it in a rehearsal."
	default:
		return ""
	}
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
