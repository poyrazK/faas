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
// to add or remove one (ADR-20261019120004 amendment 2). A failed write is
// logged: the deploy already happened, and an atomic release against a
// stale record is refused unless the Compose file still matches it.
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
	if store, ok := s.store.(state.ProjectComposeDatastoreStore); ok {
		names, known, err := store.ProjectComposeDatastores(ctx, acct.ID, project.ID)
		if err != nil {
			return api.ErrCapacity("the project's datastores could not be read")
		}
		record = releasedatastores.Record{Names: names, Known: known}
	}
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
