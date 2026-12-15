package apidserver

import (
	"context"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releasedatastores"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// recordProjectComposeDatastores remembers the datastore services a
// production project deploy declared, so a later atomic release can refuse
// to add or remove one (ADR-20261019120004 amendment 2). It runs once the
// deploy has provided and bound its datastores, before builds finish: a
// failed build does not undo a database, a cache or a binding, so the record
// follows the datastores that exist, not the release that serves. A
// datastore removed by a deploy whose build then fails reads as removed;
// the next atomic release that declares it again is refused until a normal
// deploy, which errs on the safe side. A failed write is logged: the deploy
// already happened.
func (s *server) recordProjectComposeDatastores(ctx context.Context, acct state.Account, project state.Project, environment string, managed []reposcan.Managed) {
	store, ok := s.store.(state.ProjectComposeDatastoreStore)
	if !ok || project.ID == "" || !reconcileProductionEnvironment(environment) {
		return
	}
	if err := store.SetProjectComposeDatastores(ctx, acct.ID, project.ID, releasedatastores.Names(managed)); err != nil {
		s.log.Warn("project deploy: compose datastores not recorded", slog.String("project", project.Slug), slog.String("err", err.Error()))
	}
}

// verifySafeReleaseDatastores admits an atomic release's datastores only
// when it leaves them as they are: the Compose file declares the datastores
// the project recorded, and the plan provides or binds none of them.
func (s *server) verifySafeReleaseDatastores(ctx context.Context, acct state.Account, projectSlug string, managed []reposcan.Managed,
	postgres map[string]composePostgresProvision, redis map[string]composeRedisProvision,
) *api.Problem {
	project, err := s.store.ProjectBySlug(ctx, acct.ID, projectSlug)
	if err != nil {
		return api.ErrValidation("safe deploy requires an existing project")
	}
	var record releasedatastores.Record
	store, ok := s.store.(state.ProjectComposeDatastoreStore)
	if !ok {
		if len(managed) == 0 {
			return nil
		}
		// A deploy cannot record datastores here either, so the usual
		// remedy would not help.
		return api.ErrCapacity("project datastore records are unavailable")
	}
	names, known, err := store.ProjectComposeDatastores(ctx, acct.ID, project.ID)
	if err != nil {
		return api.ErrCapacity("the project's datastores could not be read")
	}
	record = releasedatastores.Record{Names: names, Known: known}
	pending := make([]string, 0, len(postgres)+len(redis))
	for name := range postgres {
		pending = append(pending, name)
	}
	for name := range redis {
		pending = append(pending, name)
	}
	if err := releasedatastores.Verify(managed, record, pending); err != nil {
		return api.ErrValidation(err.Error())
	}
	return nil
}
