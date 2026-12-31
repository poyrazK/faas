// adr: 20261225110748
package outcomechecks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const rowValue = "alice@example.com"

type fakeStore struct {
	mu     sync.Mutex
	due    []agentstore.OutcomeCheckClaim
	limits []int
	kinds  []string
	ended  map[string]agentstore.OutcomeCheckVerdict
}

func (f *fakeStore) ClaimOutcomeChecks(_ context.Context, token string, ttl time.Duration, kinds []string, limit, perAccount int) ([]agentstore.OutcomeCheckClaim, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if token == "" || ttl <= tryTimeout || perAccount != api.AgentOutcomeCheckWorkersPerAccount {
		return nil, fmt.Errorf("token %q, ttl %s, %d per account", token, ttl, perAccount)
	}
	f.limits, f.kinds = append(f.limits, limit), kinds
	n := min(limit, len(f.due))
	out := f.due[:n]
	f.due = f.due[n:]
	return out, nil
}

func (f *fakeStore) EndOutcomeCheckTry(_ context.Context, c agentstore.OutcomeCheckClaim, v agentstore.OutcomeCheckVerdict) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ended == nil {
		f.ended = map[string]agentstore.OutcomeCheckVerdict{}
	}
	f.ended[c.ID] = v
	return nil
}

type fakeDatabases struct {
	find, query error
	result      managedpostgres.ReadOnlyQueryResult
	sql         string
	arguments   []string
	maxRows     int
	block       chan struct{}
}

func (f *fakeDatabases) FindByName(_ context.Context, accountID, name string) (managedpostgres.Database, error) {
	return managedpostgres.Database{ID: "db-1", AccountID: accountID, Name: name}, f.find
}

func (f *fakeDatabases) QueryReadOnlyArguments(ctx context.Context, _ managedpostgres.Database, sql string, arguments []string, maxRows int) (managedpostgres.ReadOnlyQueryResult, error) {
	if f.block != nil {
		<-ctx.Done()
		return managedpostgres.ReadOnlyQueryResult{}, managedpostgres.ErrUnavailable
	}
	f.sql, f.arguments, f.maxRows = sql, arguments, maxRows
	return f.result, f.query
}

func rows(values ...string) managedpostgres.ReadOnlyQueryResult {
	r := managedpostgres.ReadOnlyQueryResult{RowCount: len(values)}
	for _, v := range values {
		r.Rows = append(r.Rows, []*string{&v})
	}
	return r
}

func claim(rows int) agentstore.OutcomeCheckClaim {
	return agentstore.OutcomeCheckClaim{ID: "check-1", AccountID: "acct-1", RunID: "run-1", AppID: "app-1", Params: []string{"run-1"}, Open: 5 * time.Second,
		Check: api.AgentOutcomeCheck{Name: "written", WithinSec: 60, SQL: &api.AgentOutcomeSQLCheck{Database: "main",
			Query: "SELECT email FROM users WHERE run_id = $1", Expect: api.AgentOutcomeSQLExpect{Rows: &rows}}}}
}

func worker(store Store, databases Databases) *Worker {
	return &Worker{Store: store, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), SQL: &SQL{Databases: databases,
		Bound: func(context.Context, string, string, string) (bool, error) { return true, nil },
		Audit: func(context.Context, agentstore.OutcomeCheckClaim, string, managedpostgres.ReadOnlyQueryResult, error) {
		}}}
}

// only runs one check of a kind that needs no database.
func only(t *testing.T, w Worker, c agentstore.OutcomeCheckClaim) agentstore.OutcomeCheckVerdict {
	t.Helper()
	store := &fakeStore{due: []agentstore.OutcomeCheckClaim{c}}
	w.Store, w.Log = store, slog.New(slog.NewTextHandler(io.Discard, nil))
	if n, err := w.RunOnce(context.Background()); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if want := []string{c.Check.Kind()}; !slices.Equal(store.kinds, want) {
		t.Fatalf("claimed kinds %v, want %v", store.kinds, want)
	}
	return store.ended[c.ID]
}

// An apid claims only what it can run, and none when it can run nothing.
func TestWorkerClaimsItsKinds(t *testing.T) {
	store := &fakeStore{due: []agentstore.OutcomeCheckClaim{claim(1)}}
	w := worker(store, &fakeDatabases{result: rows("1")})
	w.Object, w.HTTP = &Objects{}, &HTTP{}
	if _, err := w.RunOnce(context.Background()); err != nil || !slices.Equal(store.kinds, []string{"sql", "object", "http"}) {
		t.Fatalf("claimed %v %v", store.kinds, err)
	}
	(&Worker{}).Run(context.Background())
}

func TestVerdicts(t *testing.T) {
	refused := func(state string) error {
		return &managedpostgres.QueryError{SQLState: state, Message: "near " + rowValue}
	}
	truncated := rows(rowValue)
	truncated.Truncated = true
	tooWide := managedpostgres.ReadOnlyQueryResult{Truncated: true}
	for name, tc := range map[string]struct {
		databases fakeDatabases
		unbound   bool
		boundErr  error
		last      bool
		state     string
		code      string
		message   string
		retry     time.Duration
	}{
		"holds":                  {databases: fakeDatabases{result: rows(rowValue)}, state: "passed"},
		"not yet":                {state: "pending", code: "not_met", message: "query returned 0 rows, expected 1", retry: 5 * time.Second},
		"not in time":            {last: true, state: "failed", code: "not_met", message: "query returned 0 rows, expected 1"},
		"too many rows":          {databases: fakeDatabases{result: truncated}, last: true, state: "failed", code: "not_met", message: "more than 1 rows"},
		"too much data":          {databases: fakeDatabases{result: tooWide}, last: true, state: "failed", code: "not_met", message: "more data than a check reads"},
		"a slow query":           {databases: fakeDatabases{query: refused("57014")}, state: "pending", code: "not_met", message: "did not finish within", retry: 5 * time.Second},
		"a slow query at last":   {databases: fakeDatabases{query: refused("57014")}, last: true, state: "failed", code: "not_met"},
		"a locked table":         {databases: fakeDatabases{query: refused("55P03")}, state: "pending", code: "not_met", retry: 5 * time.Second},
		"a refused query":        {databases: fakeDatabases{query: refused("42P01")}, state: "failed", code: "query_refused", message: "SQLSTATE 42P01"},
		"too many connections":   {databases: fakeDatabases{query: refused("53300")}, last: true, state: "pending", code: "check_unavailable", retry: 5 * time.Second},
		"a stopping server":      {databases: fakeDatabases{query: refused("57P01")}, state: "pending", code: "check_unavailable", retry: 5 * time.Second},
		"a sleeping database":    {databases: fakeDatabases{query: managedpostgres.ErrNotReady}, last: true, state: "pending", code: "check_unavailable", retry: 5 * time.Second},
		"unsupported":            {databases: fakeDatabases{query: managedpostgres.ErrUnsupported}, state: "pending", code: "check_unavailable", retry: 5 * time.Second},
		"a lost connection":      {databases: fakeDatabases{query: errors.New("dial " + rowValue)}, state: "pending", code: "check_unavailable", retry: 5 * time.Second},
		"another query runs":     {databases: fakeDatabases{query: managedpostgres.ErrQueryBusy}, last: true, state: "pending", code: "check_unavailable", retry: busyRetry},
		"no such database":       {databases: fakeDatabases{find: managedpostgres.ErrNotFound}, state: "failed", code: "database_not_found", message: `"main"`},
		"another app's database": {unbound: true, state: "failed", code: "database_not_found", message: `"main"`},
		"lookup fails":           {databases: fakeDatabases{find: errors.New("down")}, last: true, state: "pending", code: "check_unavailable", retry: 5 * time.Second},
		"bindings unreadable":    {boundErr: errors.New("down"), last: true, state: "pending", code: "check_unavailable", retry: 5 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			c := claim(1)
			c.LastTry = tc.last
			store := &fakeStore{due: []agentstore.OutcomeCheckClaim{c}}
			w := worker(store, &tc.databases)
			w.SQL.Bound = func(_ context.Context, accountID, databaseID, appID string) (bool, error) {
				if accountID != "acct-1" || databaseID != "db-1" || appID != "app-1" {
					t.Errorf("binding of %s %s %s", accountID, databaseID, appID)
				}
				return !tc.unbound, tc.boundErr
			}
			if n, err := w.RunOnce(context.Background()); n != 1 || err != nil {
				t.Fatal(n, err)
			}
			got := store.ended["check-1"]
			if got.State != tc.state || got.Code != tc.code || !strings.Contains(got.Message, tc.message) || got.Retry != tc.retry {
				t.Fatalf("verdict %+v", got)
			}
			if strings.Contains(got.Message, rowValue) {
				t.Fatalf("the verdict holds a row value: %q", got.Message)
			}
		})
	}
}

// The run's values reach the statement only as arguments, and one row more
// than expected is read.
func TestValuesAreBound(t *testing.T) {
	const value = "'; DROP TABLE users; --"
	databases := &fakeDatabases{}
	c := claim(3)
	c.Params = []string{value}
	var audited string
	w := worker(&fakeStore{due: []agentstore.OutcomeCheckClaim{c}}, databases)
	w.SQL.Audit = func(_ context.Context, c agentstore.OutcomeCheckClaim, databaseID string, _ managedpostgres.ReadOnlyQueryResult, _ error) {
		audited = c.RunID + " " + databaseID
	}
	if _, err := w.RunOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if databases.sql != c.Check.SQL.Query || !slices.Equal(databases.arguments, []string{value}) || databases.maxRows != 4 || audited != "run-1 db-1" {
		t.Fatalf("ran %q with %q for %d rows, audited %q", databases.sql, databases.arguments, databases.maxRows, audited)
	}
	limit := managedpostgres.QueryMaxRows
	for rows, want := range map[*int]int{nil: 1, &limit: limit} {
		if got := rowsToRead(api.AgentOutcomeSQLExpect{Rows: rows}); got != want {
			t.Errorf("reads %d rows, want %d", got, want)
		}
	}
}

// An apid that stops hands its check back at once, and Run waits for that.
func TestStoppingHandsTheCheckBack(t *testing.T) {
	store := &fakeStore{due: []agentstore.OutcomeCheckClaim{claim(1)}}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		worker(store, &fakeDatabases{block: make(chan struct{})}).Run(ctx)
		close(stopped)
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		store.mu.Lock()
		claimed := len(store.due) == 0
		store.mu.Unlock()
		if claimed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing was claimed")
		}
	}
	cancel()
	<-stopped
	if got, ok := store.ended["check-1"]; !ok || got.State != api.AgentOutcomeCheckPending || got.Retry != 0 {
		t.Fatalf("verdict %+v", got)
	}
}

// A finished check makes room for the next one at once, not at the next poll.
func TestFinishedCheckMakesRoom(t *testing.T) {
	const checks = 5 * api.AgentOutcomeCheckWorkers
	store := &fakeStore{}
	for i := range checks {
		c := claim(1)
		c.ID = fmt.Sprint(i)
		store.due = append(store.due, c)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := time.Now()
	go worker(store, &fakeDatabases{result: rows("1")}).Run(ctx)
	for {
		store.mu.Lock()
		done := len(store.ended)
		store.mu.Unlock()
		if done == checks {
			break
		}
		if time.Since(started) > 3*poll {
			t.Fatalf("%d of %d checks ran in %s", done, checks, 3*poll)
		}
		time.Sleep(time.Millisecond)
	}
	for _, limit := range store.limits {
		if limit < 1 || limit > api.AgentOutcomeCheckWorkers {
			t.Fatalf("claimed %d at once", limit)
		}
	}
}
