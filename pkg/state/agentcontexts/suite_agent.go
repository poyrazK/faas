package agentcontexts

// Hosted-agent suite trials (ADR-20261218233807 §7.3, amendment 8). A
// trial is an agent run whose /context drive holds only its arm's package
// version. The drive comes from a context the worker makes per arm, with
// one package source pinned to that version; the suite's end deletes it.

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

// SuiteContextPrefix starts the name of every context a suite makes;
// customers cannot use it.
const SuiteContextPrefix = agentcontext.SuiteContextPrefix

// SuiteContextName is the context of a suite's arm: the prefix, the whole
// suite ID and the arm, so two suites never share one.
func SuiteContextName(suiteID, arm string) string {
	short := "live"
	if arm == api.AgentContextSuiteArmCandidate {
		short = "cand"
	}
	return SuiteContextPrefix + suiteID + "-" + short
}

// ErrSuiteContextFailed means the arm's context could not be built; the
// error says why.
var ErrSuiteContextFailed = errors.New("agentcontexts: the suite arm's context did not build")

// EnsureSuiteContext makes the trial's arm context when it is missing and
// returns name@version once a version is ready. ready false: still
// building. The context is not counted against AgentContextsMax: it lives
// only as long as the suite.
func (s *Store) EnsureSuiteContext(ctx context.Context, w SuiteTrialWork) (ref string, ready bool, err error) {
	name := SuiteContextName(w.SuiteID, w.Arm)
	row, err := s.contextRow(ctx, w.AccountID, name)
	if errors.Is(err, ErrNotFound) {
		row, err = s.createSuiteContext(ctx, w, name)
	}
	if err != nil {
		return "", false, err
	}
	b, err := s.q.LatestBuild(ctx, s.pool, row.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, fmt.Errorf("%w: %s has no build", ErrSuiteContextFailed, name)
	}
	if err != nil {
		return "", false, err
	}
	switch {
	case b.State == "failed":
		return "", false, fmt.Errorf("%w: %s: %s", ErrSuiteContextFailed, b.ErrorCode, b.Error)
	case b.State != "resolved" || !b.VersionID.Valid:
		return "", false, nil
	}
	v, err := s.q.ContextVersionByID(ctx, s.pool, b.VersionID)
	if err != nil {
		return "", false, err
	}
	switch v.Status {
	case "ready":
		return fmt.Sprintf("%s@%d", name, v.Version), true, nil
	case "building":
		return "", false, nil
	}
	return "", false, fmt.Errorf("%w: version %d is %s %s", ErrSuiteContextFailed, v.Version, v.Status, v.ErrorCode)
}

func (s *Store) createSuiteContext(ctx context.Context, w SuiteTrialWork, name string) (sqlc.AgentContext, error) {
	req, err := agentcontext.NormalizeContext(api.CreateAgentContextRequest{Name: name,
		Description: fmt.Sprintf("Suite %s, %s arm: %s@%d. Deleted when the suite ends.", w.SuiteID, w.Arm, w.Package, w.Version),
		Refresh:     api.AgentContextRefreshManual,
		Sources:     []api.AgentContextSource{{Name: w.SourceName, Kind: api.AgentContextSourcePackage, Package: fmt.Sprintf("%s@%d", w.Package, w.Version)}}}, 1)
	if err != nil {
		return sqlc.AgentContext{}, err
	}
	sources, perms, err := marshalSpec(req.Sources, req.Permissions)
	if err != nil {
		return sqlc.AgentContext{}, err
	}
	var row sqlc.AgentContext
	err = s.write(ctx, w.AccountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		row, err = s.q.InsertContext(ctx, tx, sqlc.InsertContextParams{AccountID: acct, Name: req.Name, Description: req.Description,
			Sources: sources, Permissions: perms, Refresh: req.Refresh})
		if isUnique(err) {
			// Another worker made it first.
			row, err = s.q.GetContext(ctx, tx, sqlc.GetContextParams{AccountID: acct, Name: name})
			return err
		}
		if err != nil {
			return err
		}
		_, err = s.requestBuild(ctx, tx, row, api.AgentContextBuildCreate)
		return err
	})
	return row, err
}

// deleteSuiteContexts removes the contexts a suite made.
func (s *Store) deleteSuiteContexts(ctx context.Context, accountID, suiteID string) error {
	for _, arm := range []string{api.AgentContextSuiteArmLive, api.AgentContextSuiteArmCandidate} {
		if err := s.DeleteContext(ctx, accountID, SuiteContextName(suiteID, arm)); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	return nil
}
