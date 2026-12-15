// adr: 20261204214006 — a database task runs as its database's console
// login: apid issues it with a new password for each task and turns it off
// once the task ends.
package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// postgresDatabaseTaskAdmitTimeout bounds admitting a task once its login
	// is being issued. A provider may have to wake a suspended database to
	// set the password, which can outlast apid's 5 s request budget, so
	// admission runs detached from it (reqbudget.Detached).
	postgresDatabaseTaskAdmitTimeout = 90 * time.Second
	// postgresDatabaseTaskLoginSweepInterval is how often apid looks for
	// ended tasks whose login is still on. schedd ends tasks; until it
	// signals apid, the sweep is how a login is turned off.
	postgresDatabaseTaskLoginSweepInterval = 15 * time.Second
	// postgresDatabaseTaskLoginOffTimeout bounds turning one login off.
	postgresDatabaseTaskLoginOffTimeout = 60 * time.Second
	postgresDatabaseTaskLoginSweepPage  = 100
)

// postgresDatabaseTaskLoginError is a refused or failed login issue, told
// apart from a refused insert when the handler answers.
type postgresDatabaseTaskLoginError struct{ err error }

func (e postgresDatabaseTaskLoginError) Error() string {
	return "issue console login: " + e.err.Error()
}
func (e postgresDatabaseTaskLoginError) Unwrap() error { return e.err }

// recordPostgresDatabaseTask issues the task's console login and records the
// task with it, under the database's login lock (ADR-20261204214006 §4). A
// new password cuts off whoever held the last one, so it is issued only
// while no other task of the database is in progress; the lock keeps a
// concurrent admission or the sweep from acting in between. A login whose
// task could not be recorded is turned off again.
func (s *server) recordPostgresDatabaseTask(ctx context.Context, store postgresDatabaseTaskStores, database managedpostgres.Database, p state.CreatePostgresDatabaseTaskParams) (state.PostgresDatabaseTask, error) {
	release, err := store.AcquirePostgresDatabaseTaskLoginLock(ctx, database.ID)
	if err != nil {
		return state.PostgresDatabaseTask{}, err
	}
	defer release(context.WithoutCancel(ctx))
	busy, err := store.PostgresDatabaseTaskInProgress(ctx, database.ID)
	if err != nil {
		return state.PostgresDatabaseTask{}, err
	}
	if busy {
		return state.PostgresDatabaseTask{}, state.ErrPostgresDatabaseTaskActive
	}
	p.ID = uuid.NewString()
	p.CredentialCiphertext, err = s.managedPostgres.IssueSealedConsoleLogin(ctx, database, p.Mode, p.ID)
	if err != nil {
		return state.PostgresDatabaseTask{}, postgresDatabaseTaskLoginError{err}
	}
	task, err := store.CreatePostgresDatabaseTask(ctx, p)
	if err != nil {
		offCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postgresDatabaseTaskLoginOffTimeout)
		defer cancel()
		if offErr := s.managedPostgres.DisableConsoleLogin(offCtx, database, p.Mode); offErr != nil {
			// No task holds the new password; the next task's login
			// replaces it.
			s.log.Warn("database task: could not turn off the login of a task that was not recorded",
				"database", database.ID, "mode", string(p.Mode), "err", offErr)
		}
		return state.PostgresDatabaseTask{}, err
	}
	return task, nil
}

// postgresDatabaseTaskLoginProblem answers a login that could not be issued.
// A backend without console logins cannot run database tasks.
func postgresDatabaseTaskLoginProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, managedpostgres.ErrUnsupported):
		api.WriteProblem(w, api.ErrPostgresDatabaseTaskUnsupported())
	case errors.Is(err, managedpostgres.ErrNotReady):
		api.WriteProblem(w, api.ErrPostgresDatabaseNotReady("no longer ready"))
	default:
		managedPostgresProblem(w, err)
	}
}

// runPostgresDatabaseTaskLoginSweep turns off the login of every task that
// ended with its login still on (ADR-20261204214006 §4).
func (s *server) runPostgresDatabaseTaskLoginSweep(ctx context.Context) {
	store, ok := s.store.(state.PostgresDatabaseTaskLoginStore)
	if !ok || s.managedPostgres == nil {
		return
	}
	ticker := time.NewTicker(postgresDatabaseTaskLoginSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if err := s.sweepPostgresDatabaseTaskLogins(ctx, store); err != nil && ctx.Err() == nil {
			s.log.Warn("database task login sweep", "err", err)
		}
	}
}

// sweepPostgresDatabaseTaskLogins makes one pass over the ended tasks whose
// login is on. A task whose login cannot be turned off now stays listed and
// is tried again next pass; it never holds up the tasks after it.
func (s *server) sweepPostgresDatabaseTaskLogins(ctx context.Context, store state.PostgresDatabaseTaskLoginStore) error {
	var cursor state.PostgresDatabaseTaskLoginCursor
	for {
		page, err := store.PostgresDatabaseTaskLoginsToTurnOff(ctx, cursor, postgresDatabaseTaskLoginSweepPage)
		if err != nil {
			return err
		}
		for _, ref := range page {
			if err := s.turnOffPostgresDatabaseTaskLogin(ctx, store, ref); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.log.Warn("database task: could not turn off the login", "task", ref.ID, "database", ref.DatabaseID, "err", err)
			}
		}
		if len(page) < postgresDatabaseTaskLoginSweepPage {
			return nil
		}
		cursor = page[len(page)-1].Cursor()
	}
}

// turnOffPostgresDatabaseTaskLogin turns one ended task's login off under
// the database's login lock and records it. A task that never had a login,
// or whose password a later task's login already replaced, is only
// recorded: the later task turns the login off when it ends.
func (s *server) turnOffPostgresDatabaseTaskLogin(ctx context.Context, store state.PostgresDatabaseTaskLoginStore, ref state.PostgresDatabaseTaskLoginRef) error {
	release, err := store.AcquirePostgresDatabaseTaskLoginLock(ctx, ref.DatabaseID)
	if err != nil {
		return err
	}
	defer release(context.WithoutCancel(ctx))
	login, err := store.PostgresDatabaseTaskLogin(ctx, ref.ID)
	switch {
	case errors.Is(err, state.ErrNotFound):
		return nil
	case err != nil:
		return err
	case login.DisabledAt != nil || !login.Ended():
		return nil
	}
	if login.IssuedAt != nil && !login.Superseded {
		if err := s.disablePostgresDatabaseTaskLogin(ctx, login); err != nil {
			return err
		}
	}
	_, err = store.MarkPostgresDatabaseTaskLoginOff(ctx, login.ID)
	return err
}

// disablePostgresDatabaseTaskLogin turns off the console login of the
// task's mode. A database that is gone or being deleted takes its logins
// with it.
func (s *server) disablePostgresDatabaseTaskLogin(ctx context.Context, login state.PostgresDatabaseTaskLogin) error {
	database, err := s.managedPostgres.Get(ctx, login.AccountID, login.DatabaseID)
	switch {
	case errors.Is(err, managedpostgres.ErrNotFound):
		return nil
	case err != nil:
		return err
	case database.State == managedpostgres.StateDeleting || database.State == managedpostgres.StateDeleted:
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, postgresDatabaseTaskLoginOffTimeout)
	defer cancel()
	return s.managedPostgres.DisableConsoleLogin(callCtx, database, login.Mode)
}
