package outcomechecks

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// busyRetry is the wait when another query of the database was running.
const busyRetry = time.Second

// Databases reads managed Postgres; *managedpostgres.Service implements it.
type Databases interface {
	FindByName(ctx context.Context, accountID, name string) (managedpostgres.Database, error)
	QueryReadOnlyArguments(ctx context.Context, database managedpostgres.Database, sql string, arguments []string, maxRows int) (managedpostgres.ReadOnlyQueryResult, error)
}

// SQL runs a check's statement as its database's agent query login.
type SQL struct {
	Databases Databases
	// Bound reports whether the app holds a live binding to the database.
	Bound func(ctx context.Context, accountID, databaseID, appID string) (bool, error)
	// Audit records that a statement ran, never its text, values or rows.
	Audit func(ctx context.Context, c agentstore.OutcomeCheckClaim, databaseID string, result managedpostgres.ReadOnlyQueryResult, err error)
}

func (s *SQL) try(ctx context.Context, a attempt, check api.AgentOutcomeSQLCheck) (agentstore.OutcomeCheckVerdict, string) {
	notFound := fmt.Sprintf("no managed Postgres database named %q is bound to the agent's app", check.Database)
	database, err := s.Databases.FindByName(ctx, a.c.AccountID, check.Database)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		return a.refused(api.AgentOutcomeCodeDatabaseNotFound, notFound)
	}
	if err != nil {
		return a.unavailable("the database could not be looked up")
	}
	// A check reads only a database bound to its agent's app, so whoever may
	// change this app cannot reach another app's data through one.
	bound, err := s.Bound(ctx, a.c.AccountID, database.ID, a.c.AppID)
	if err != nil {
		return a.unavailable("the database's bindings could not be read")
	}
	if !bound {
		return a.refused(api.AgentOutcomeCodeDatabaseNotFound, notFound)
	}
	result, err := s.Databases.QueryReadOnlyArguments(ctx, database, check.Query, a.c.Params, rowsToRead(check.Expect))
	if errors.Is(err, managedpostgres.ErrQueryBusy) {
		verdict, _ := a.unavailable("another query of the database was running")
		verdict.Retry = busyRetry
		return verdict, resultBusy
	}
	s.Audit(ctx, a.c, database.ID, result, err)
	var refused *managedpostgres.QueryError
	switch {
	case errors.As(err, &refused):
		switch sqlstateKind(refused.SQLState) {
		case sqlstateSlow:
			return a.notMet(fmt.Sprintf("the query did not finish within %s", managedpostgres.QueryStatementTimeout))
		case sqlstateServer:
			return a.unavailable(fmt.Sprintf("the database could not run the query (SQLSTATE %s)", refused.SQLState))
		}
		return a.refused(api.AgentOutcomeCodeQueryRefused, fmt.Sprintf("PostgreSQL refused the query (SQLSTATE %s)", refused.SQLState))
	case errors.Is(err, managedpostgres.ErrNotReady):
		return a.unavailable("the database is not ready")
	case errors.Is(err, managedpostgres.ErrUnsupported):
		return a.unavailable("the database does not support read-only queries")
	case err != nil:
		return a.unavailable("the query could not run")
	}
	return a.judged(evaluate(check, result))
}

// rowsToRead is one row more than the check expects, enough to see that there
// are too many.
func rowsToRead(expect api.AgentOutcomeSQLExpect) int {
	if expect.Rows == nil {
		return 1
	}
	return min(*expect.Rows+1, managedpostgres.QueryMaxRows)
}

func evaluate(check api.AgentOutcomeSQLCheck, result managedpostgres.ReadOnlyQueryResult) []string {
	rows, counted := 1, check.Expect.Rows != nil
	if counted {
		rows = *check.Expect.Rows
	}
	switch {
	case result.Truncated && result.RowCount < rows:
		return []string{"the query returned more data than a check reads; select fewer columns"}
	case counted && (result.Truncated || result.RowCount > rows):
		return []string{fmt.Sprintf("query returned more than %d rows", rows)}
	}
	var first *string
	hasFirst := len(result.Rows) > 0 && len(result.Rows[0]) > 0
	if hasFirst {
		first = result.Rows[0][0]
	}
	return outcomecheck.Evaluate(check, result.RowCount, hasFirst, first)
}

type sqlstate int

const (
	sqlstateRefused sqlstate = iota // the statement cannot succeed
	sqlstateSlow                    // it was not answered in time
	sqlstateServer                  // the server could not run it now
)

// sqlstateKind sorts PostgreSQL's error codes. A statement that ran out of
// time or waited for a lock does not hold yet. Connection, rollback, resource,
// operator and system errors say nothing about the statement.
func sqlstateKind(code string) sqlstate {
	if code == "57014" || code == "55P03" {
		return sqlstateSlow
	}
	if len(code) == 5 {
		switch code[:2] {
		case "08", "40", "53", "57", "58", "XX":
			return sqlstateServer
		}
	}
	return sqlstateRefused
}
