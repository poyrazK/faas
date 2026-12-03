package api

// adr: 20261203140817

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// CodeDevPostgresLocalLoginLimit is returned when a developer session
// already holds DevPostgresLocalLoginsPerSession open local logins.
const CodeDevPostgresLocalLoginLimit = "dev_postgres_local_login_limit"

// CodeDevPostgresNotProvisioned is returned when a developer session has
// no developer database to issue a local login for.
const CodeDevPostgresNotProvisioned = "dev_postgres_not_provisioned"

// DevPostgresLocalLoginRequest asks for a local login on the developer
// session's database (ADR-20261203140817).
type DevPostgresLocalLoginRequest struct {
	WorkspaceID string `json:"workspace_id"`
}

// DevPostgresLocalLoginResponse carries a local login's connection URLs.
// They are returned once and never stored.
type DevPostgresLocalLoginResponse struct {
	ID         string    `json:"id"`
	DatabaseID string    `json:"database_id"`
	ExpiresAt  time.Time `json:"expires_at"`
	// DatabaseURL is a read_write login, as the session app's DATABASE_URL.
	DatabaseURL string `json:"database_url"`
	// MigrationDatabaseURL can change the schema, as the session app's
	// MIGRATION_DATABASE_URL.
	MigrationDatabaseURL string `json:"migration_database_url"`
}

// ErrDevPostgresLocalLoginLimit is the 409 for a session that already holds
// its limit of open local logins.
func ErrDevPostgresLocalLoginLimit(observed int) *Problem {
	return NewProblem(http.StatusConflict, CodeDevPostgresLocalLoginLimit,
		"Local database login limit reached",
		fmt.Sprintf("A developer session holds at most %d open local database logins; this one has %d. Stop another `gregale dev --local` run of this session, or wait for its logins to expire.",
			DevPostgresLocalLoginsPerSession, observed)).
		WithLimit(int64(DevPostgresLocalLoginsPerSession), int64(observed)).
		WithDocs(docsBase + "/dev#the-sessions-data-for-a-compose-project")
}

// CodeDevSessionLeaseEnded is returned for a developer session whose lease
// has ended and that is waiting to be torn down.
const CodeDevSessionLeaseEnded = "dev_session_lease_ended"

// ErrDevSessionLeaseEnded is the 409 for a local login on a session whose
// lease has ended.
func ErrDevSessionLeaseEnded(app string) *Problem {
	return NewProblem(http.StatusConflict, CodeDevSessionLeaseEnded,
		"Developer session expired",
		fmt.Sprintf("Developer session %s has passed the end of its lease. Run `gregale dev --postgres` in this directory to renew it.", app)).
		WithDocs(docsBase + "/dev#the-sessions-data-for-a-compose-project")
}

// ErrDevPostgresNotProvisioned is the 404 for a session without a ready
// developer database.
func ErrDevPostgresNotProvisioned(app string) *Problem {
	return NewProblem(http.StatusNotFound, CodeDevPostgresNotProvisioned,
		"No developer database",
		fmt.Sprintf("Developer session %s has no ready database. Run `gregale dev --postgres` in this directory first.", app)).
		WithDocs(docsBase + "/dev#the-sessions-data-for-a-compose-project")
}

// IssueDevPostgresLocalLogin asks for a local login on the developer
// session's database (POST /v1/dev/sessions/{project}/postgres/local-logins).
func (c *Client) IssueDevPostgresLocalLogin(ctx context.Context, project, workspaceID string) (DevPostgresLocalLoginResponse, error) {
	var out DevPostgresLocalLoginResponse
	req := DevPostgresLocalLoginRequest{WorkspaceID: workspaceID}
	return out, c.do(ctx, http.MethodPost, "/v1/dev/sessions/"+url.PathEscape(project)+"/postgres/local-logins", req, &out)
}

// RevokeDevPostgresLocalLogin drops a local login
// (DELETE /v1/dev/sessions/{project}/postgres/local-logins/{id}).
func (c *Client) RevokeDevPostgresLocalLogin(ctx context.Context, project, workspaceID, id string) error {
	path := "/v1/dev/sessions/" + url.PathEscape(project) + "/postgres/local-logins/" + url.PathEscape(id) +
		"?" + url.Values{"workspace_id": {workspaceID}}.Encode()
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}
