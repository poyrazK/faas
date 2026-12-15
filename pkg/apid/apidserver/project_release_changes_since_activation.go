package apidserver

import (
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getProjectChangesSinceActivation(w http.ResponseWriter, r *http.Request, acct state.Account, project state.Project,
	history state.ProjectReleaseActivationEventStore, environment, activationID string, kind api.ProjectReleaseChangeKind, rawThrough, rawBefore string) {
	if kind == api.ProjectReleaseChangeActivation {
		api.WriteProblem(w, api.ErrValidation("since_activation supports config, flag, gateway, sealed, and workload_config changes"))
		return
	}
	scope := projectReleaseChangeCursor{Version: 1, Project: project.ID, Environment: environment, Target: activationID, Filter: kind}
	now := time.Now().UTC()
	through, before, err := projectReleaseSinceBounds(&scope, rawThrough, rawBefore, now)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	ctx := r.Context()
	diff, err := history.ProjectReleaseActivationDiff(ctx, acct.ID, project.ID, environment, activationID)
	if err != nil {
		s.writeProjectReleaseReadError(w, err)
		return
	}
	if through.Before(diff.Activation.RecordedAt) || !before.At.IsZero() && (!before.At.After(diff.Activation.RecordedAt) || before.At.After(through)) {
		api.WriteProblem(w, api.ErrValidation("change window is outside the selected activation interval"))
		return
	}
	if diff.Activation.EndedAt != nil && !through.Before(*diff.Activation.EndedAt) {
		writeProjectReleaseSinceConflict(w)
		return
	}
	// The list cursor is exclusive. The maximal UUID includes activations
	// recorded at the cutoff when looking up the graph in effect then.
	newest, err := history.ListProjectReleaseActivationEvents(ctx, acct.ID, project.ID, environment,
		cursor.Key{CreatedAt: through, ID: "ffffffff-ffff-ffff-ffff-ffffffffffff"}, 1)
	if err != nil {
		s.writeProjectReleaseReadError(w, err)
		return
	}
	if len(newest) == 0 || newest[0].ID != activationID {
		writeProjectReleaseSinceConflict(w)
		return
	}
	if rawThrough == "" && rawBefore == "" {
		releases := s.store.(state.ProjectReleaseSetReader)
		active, err := releases.ActiveProjectReleaseSet(ctx, acct.ID, project.ID, environment)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			s.writeProjectReleaseReadError(w, err)
			return
		}
		if err != nil || active.ID != diff.Activation.ReleaseID {
			writeProjectReleaseSinceConflict(w)
			return
		}
	}
	diff.Project, diff.Environment = project.Slug, environment
	configWindow := s.loadProjectReleaseConfigEvidence(r, acct, project, &diff, diff.Activation.RecordedAt, through, true, false, 0)
	s.loadProjectReleaseFlagEvidence(r, acct, project, &diff, diff.Activation.RecordedAt, through, false, 0)
	diff.GatewayPolicy = s.projectReleaseGatewayPolicy(r, acct, project, history, diff, through)
	diff.SealedVariables = s.projectReleaseSealedVariableSummary(r, acct, project, diff, through)
	diff.ChangeTimeline = s.projectReleaseChangeTimeline(r, acct, project, history, diff, scope, before, through, configWindow)
	writeJSON(w, http.StatusOK, diff)
}

func writeProjectReleaseSinceConflict(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
		"Activation changed", "refresh release history and open changes from the active activation"))
}

func projectReleaseSinceBounds(scope *projectReleaseChangeCursor, rawThrough, rawBefore string, now time.Time) (time.Time, projectReleaseChangeKey, error) {
	// Match PostgreSQL and the Python SDK's timestamp precision so they
	// can round-trip a cutoff without changing the cursor scope.
	through := now.Truncate(time.Microsecond)
	var decoded projectReleaseChangeCursor
	if rawBefore != "" {
		var err error
		decoded, err = parseProjectReleaseChangeCursor(rawBefore)
		if err != nil || decoded.Through == "" {
			return time.Time{}, projectReleaseChangeKey{}, errProjectReleaseChangeCursor
		}
		if rawThrough == "" {
			rawThrough = decoded.Through
		}
	}
	if rawThrough != "" {
		pinned, err := time.Parse(time.RFC3339Nano, rawThrough)
		if err != nil || pinned.IsZero() || pinned.After(now) {
			return time.Time{}, projectReleaseChangeKey{}, errors.New("change_through must be a timestamp at or before the current time")
		}
		through = pinned.UTC()
	}
	scope.Through = through.Format(time.RFC3339Nano)
	if rawBefore == "" {
		return through, projectReleaseChangeKey{}, nil
	}
	key, err := decoded.keyFor(*scope)
	return through, key, err
}
