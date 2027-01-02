package agentcontexts

// Proposals (ADR-20261218233807 §8): a correction becomes a draft version,
// the live version plus an edit. Without draft_with the correction is
// appended to a file; with draft_with a model drafts a unified diff
// (outboundd), which apid then applies (MaterializeDrafts).

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

var (
	// ErrProposalsLimit means the account has
	// api.AgentContextProposalsPendingMax proposals still drafting.
	ErrProposalsLimit = errors.New("agentcontexts: too many proposals drafting")
	// ErrProposalState means the proposal cannot move that way: only a
	// ready proposal is promoted, and a promoted one is not discarded.
	ErrProposalState = errors.New("agentcontexts: proposal is not in a state that allows this")
	// ErrProposalStale means the package's live version moved after the
	// proposal was drafted from it; promoting would drop those changes.
	ErrProposalStale = errors.New("agentcontexts: the live version changed since the proposal was drafted")
	// ErrNoGitSource means the package follows no branch.
	ErrNoGitSource = errors.New("agentcontexts: the package follows no branch")
	// ErrDraftWithUnavailable means draft_with names no AI integration of
	// the account.
	ErrDraftWithUnavailable = errors.New("agentcontexts: draft_with is not an AI integration of the account")
)

// CheckProposal validates a proposal request and returns its path.
func CheckProposal(req api.AgentContextProposalRequest) (string, error) {
	if err := checkText("correction", req.Correction, 1, api.AgentContextAnswerMaxBytes); err != nil {
		return "", err
	}
	if req.Run != "" && !agentcontext.ValidRunKey(req.Run) {
		return "", invalid("", "run must be a context run key")
	}
	path := req.Path
	if path == "" {
		path = api.AgentContextCorrectionsPath
	}
	if err := agentcontext.CheckEditPath(path); err != nil {
		return "", err
	}
	if req.DraftWith == "" && req.Model != "" {
		return "", invalid("", "model needs draft_with")
	}
	if req.DraftWith != "" && (strings.TrimSpace(req.Model) == "" || len(req.Model) > 256) {
		return "", invalid("", "draft_with needs a model of 1 to 256 bytes")
	}
	return path, nil
}

func correctionHeading(run string) string {
	if run == "" {
		return "Correction"
	}
	return "Correction from run " + run
}

// Propose records a correction to a package's live version. Without
// draft_with the draft version is made now and the proposal is ready;
// with it the proposal waits, drafting, for the model.
func (s *Store) Propose(ctx context.Context, accountID string, plan api.Plan, name string, req api.AgentContextProposalRequest) (api.AgentContextProposal, error) {
	path, err := CheckProposal(req)
	if err != nil {
		return api.AgentContextProposal{}, err
	}
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextProposal{}, err
	}
	pkg, err := s.q.PackageByName(ctx, s.pool, sqlc.PackageByNameParams{AccountID: acct, Name: name})
	if err != nil {
		return api.AgentContextProposal{}, notFound(err)
	}
	if !pkg.LiveVersion.Valid {
		return api.AgentContextProposal{}, ErrNotFound
	}
	insert := sqlc.InsertProposalParams{AccountID: acct, PackageID: pkg.ID, BaseVersion: pkg.LiveVersion.Int32, RunKey: req.Run,
		Correction: req.Correction, Path: path}
	if req.DraftWith == "" {
		v, base, err := s.draft(ctx, accountID, plan, name, "correction: "+firstLine(req.Correction), func(files map[string][]byte) error {
			files[path] = agentcontext.AppendSection(files[path], correctionHeading(req.Run), req.Correction)
			return nil
		})
		if err != nil {
			return api.AgentContextProposal{}, err
		}
		insert.BaseVersion, insert.Status = int32(base), api.AgentContextProposalReady
		insert.Version = pgtype.Int4{Int32: int32(v.Version), Valid: true}
		row, err := s.q.InsertProposal(ctx, s.pool, insert)
		return proposalView(row, name), err
	}
	with, err := id(req.DraftWith)
	if err != nil {
		return api.AgentContextProposal{}, ErrDraftWithUnavailable
	}
	var out api.AgentContextProposal
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		ok, err := s.q.IntegrationIsAI(ctx, tx, sqlc.IntegrationIsAIParams{ID: with, AccountID: acct})
		if err != nil {
			return err
		}
		if !ok {
			return ErrDraftWithUnavailable
		}
		n, err := s.q.CountPendingProposals(ctx, tx, acct)
		if err != nil {
			return err
		}
		if n >= api.AgentContextProposalsPendingMax {
			return ErrProposalsLimit
		}
		insert.Status, insert.DraftWith, insert.Model = api.AgentContextProposalDrafting, with, strings.TrimSpace(req.Model)
		row, err := s.q.InsertProposal(ctx, tx, insert)
		out = proposalView(row, name)
		return err
	})
	return out, err
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func proposalView(p sqlc.AgentContextProposal, name string) api.AgentContextProposal {
	out := api.AgentContextProposal{ID: idString(p.ID), Package: name, BaseVersion: int(p.BaseVersion), Version: intPtr(p.Version),
		Status: p.Status, RunKey: p.RunKey, Correction: p.Correction, Path: p.Path, Model: p.Model, ErrorCode: p.ErrorCode,
		CreatedAt: p.CreatedAt.Time, UpdatedAt: p.UpdatedAt.Time}
	if p.DraftWith.Valid {
		out.DraftWith = idString(p.DraftWith)
	}
	if p.PullRequestNumber > 0 {
		out.PullRequest = &api.AgentContextPullRequest{Number: p.PullRequestNumber, URL: p.PullRequestUrl}
	}
	// drafted is internal: the diff is in and apid is applying it.
	if out.Status == "drafted" {
		out.Status = api.AgentContextProposalDrafting
	}
	return out
}

// ListProposals lists a package's proposals, newest first.
func (s *Store) ListProposals(ctx context.Context, accountID, name string) ([]api.AgentContextProposal, error) {
	pkg, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListProposals(ctx, s.pool, sqlc.ListProposalsParams{PackageID: pkg.ID, Lim: api.AgentContextProposalsListMax})
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentContextProposal, 0, len(rows))
	for _, r := range rows {
		out = append(out, proposalView(r, name))
	}
	return out, nil
}

func (s *Store) proposal(ctx context.Context, accountID, name, proposalID string) (sqlc.AgentContextProposal, pgtype.UUID, error) {
	pkg, acct, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return sqlc.AgentContextProposal{}, acct, err
	}
	pid, err := id(proposalID)
	if err != nil {
		return sqlc.AgentContextProposal{}, acct, err
	}
	row, err := s.q.GetProposal(ctx, s.pool, sqlc.GetProposalParams{ID: pid, PackageID: pkg.ID})
	return row, acct, notFound(err)
}

// Proposal returns one proposal and the runs that used its base version.
func (s *Store) Proposal(ctx context.Context, accountID, name, proposalID string) (api.AgentContextProposal, error) {
	row, acct, err := s.proposal(ctx, accountID, name, proposalID)
	if err != nil {
		return api.AgentContextProposal{}, err
	}
	out := proposalView(row, name)
	pkg, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return out, err
	}
	if err := s.addTests(ctx, &out, row, pkg); err != nil {
		return out, err
	}
	runs, err := s.q.BaseRuns(ctx, s.pool, sqlc.BaseRunsParams{AccountID: acct, PackageID: row.PackageID, Version: row.BaseVersion,
		Lim: api.AgentContextProposalRunsShown})
	if err != nil {
		return out, err
	}
	for _, r := range runs {
		out.BaseRuns = int(r.Total)
		out.BaseRunKeys = append(out.BaseRunKeys, r.RunKey)
	}
	return out, nil
}

// PromoteProposal makes a ready proposal's version live, only while the
// version it was drafted from is still live.
func (s *Store) PromoteProposal(ctx context.Context, accountID, name, proposalID string) (api.AgentContextProposal, error) {
	row, _, err := s.proposal(ctx, accountID, name, proposalID)
	if err != nil {
		return api.AgentContextProposal{}, err
	}
	if row.Status != api.AgentContextProposalReady || !row.Version.Valid {
		return api.AgentContextProposal{}, ErrProposalState
	}
	draft := int(row.Version.Int32)
	if _, err := s.move(ctx, accountID, name, func(p sqlc.AgentContextPackage) (live, prev *int, err error) {
		if !p.LiveVersion.Valid || p.LiveVersion.Int32 != row.BaseVersion {
			return nil, nil, ErrProposalStale
		}
		return &draft, intPtr(p.LiveVersion), nil
	}, func(tx pgx.Tx) error {
		if row, err = s.q.SetProposalStatus(ctx, tx, sqlc.SetProposalStatusParams{ID: row.ID, Status: api.AgentContextProposalPromoted}); err != nil {
			return err
		}
		return s.answerFixTopics(ctx, tx, row, name)
	}); err != nil {
		return api.AgentContextProposal{}, err
	}
	return proposalView(row, name), nil
}

// DiscardProposal discards a proposal that was not promoted. Its draft
// version stays until pruning removes it.
func (s *Store) DiscardProposal(ctx context.Context, accountID, name, proposalID string) (api.AgentContextProposal, error) {
	row, _, err := s.proposal(ctx, accountID, name, proposalID)
	if err != nil {
		return api.AgentContextProposal{}, err
	}
	if row.Status == api.AgentContextProposalPromoted {
		return api.AgentContextProposal{}, ErrProposalState
	}
	row, err = s.q.SetProposalStatus(ctx, s.pool, sqlc.SetProposalStatusParams{ID: row.ID, Status: api.AgentContextProposalDiscarded,
		ErrorCode: row.ErrorCode})
	return proposalView(row, name), err
}

// ProposalEdit is what a proposal's pull request is made from: the branch
// the package follows, and every file of the base and draft versions.
type ProposalEdit struct {
	Proposal    api.AgentContextProposal
	Source      api.AgentContextGitSource
	Base, Draft map[string][]byte
}

// ProposalEdit reads a ready or promoted proposal for a pull request. A
// promoted one is not in the repository yet either.
func (s *Store) ProposalEdit(ctx context.Context, accountID, name, proposalID string) (ProposalEdit, error) {
	row, _, err := s.proposal(ctx, accountID, name, proposalID)
	if err != nil {
		return ProposalEdit{}, err
	}
	if row.Status != api.AgentContextProposalReady && row.Status != api.AgentContextProposalPromoted || !row.Version.Valid {
		return ProposalEdit{}, ErrProposalState
	}
	out := ProposalEdit{Proposal: proposalView(row, name)}
	if out.Proposal.PullRequest != nil {
		return out, nil
	}
	if out.Source, err = s.GitSource(ctx, accountID, name); errors.Is(err, ErrNotFound) {
		return ProposalEdit{}, ErrNoGitSource
	} else if err != nil {
		return ProposalEdit{}, err
	}
	if out.Base, _, err = s.versionFiles(ctx, row.PackageID, int(row.BaseVersion)); err == nil {
		out.Draft, _, err = s.versionFiles(ctx, row.PackageID, int(row.Version.Int32))
	}
	if errors.Is(err, ErrNotFound) {
		return ProposalEdit{}, ErrProposalStale // Pruning removed a version.
	}
	return out, err
}

// SetProposalPullRequest records the pull request opened for a proposal.
func (s *Store) SetProposalPullRequest(ctx context.Context, accountID, name, proposalID string, pr api.AgentContextPullRequest) (api.AgentContextProposal, error) {
	row, _, err := s.proposal(ctx, accountID, name, proposalID)
	if err != nil {
		return api.AgentContextProposal{}, err
	}
	row, err = s.q.SetProposalPullRequest(ctx, s.pool, sqlc.SetProposalPullRequestParams{ID: row.ID, PullRequestNumber: pr.Number, PullRequestUrl: pr.URL})
	return proposalView(row, name), notFound(err)
}

// MaterializeDrafts applies up to limit drafted diffs (outboundd's
// draft_with results) to their base versions as draft versions. A diff that
// does not apply, or whose result a push refuses, fails the proposal with
// the problem's code; any other error leaves it drafted for the next pass.
// Two replicas applying one diff make one version: a push identical to the
// latest version returns it.
func (s *Store) MaterializeDrafts(ctx context.Context, limit int) (int, error) {
	rows, err := s.q.DraftedProposals(ctx, s.pool, int32(limit))
	if err != nil {
		return 0, err
	}
	done := 0
	for _, p := range rows {
		if err := s.materialize(ctx, p); err != nil {
			return done, err
		}
		done++
	}
	return done, nil
}

func (s *Store) materialize(ctx context.Context, p sqlc.DraftedProposalsRow) error {
	plan, err := s.q.AccountPlan(ctx, s.pool, p.AccountID)
	if err != nil {
		return notFound(err)
	}
	accountID := idString(p.AccountID)
	files, manifest, err := s.versionFiles(ctx, p.PackageID, int(p.BaseVersion))
	status, code, version := api.AgentContextProposalFailed, "agent_context_draft_base_gone", pgtype.Int4{}
	if err == nil {
		var edited map[string][]byte
		var b agentcontext.Bundle
		edited, _, err = agentcontext.ApplyUnifiedDiff(files, p.DraftDiff)
		if err == nil {
			b, err = agentcontext.EditBundle(manifest, edited)
		}
		var res api.AgentContextPushResult
		if err == nil {
			res, err = s.Push(ctx, accountID, api.Plan(plan), b, "drafted correction: "+firstLine(p.Correction), false)
		}
		var prob *agentcontext.Problem
		switch {
		case err == nil:
			status, code, version = api.AgentContextProposalReady, "", pgtype.Int4{Int32: int32(res.Version.Version), Valid: true}
		case errors.As(err, &prob):
			code = prob.Code
		case errors.Is(err, ErrStorageLimit):
			code = "agent_context_quota_exceeded"
		default:
			return err
		}
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	return s.q.FinishDraft(ctx, s.pool, sqlc.FinishDraftParams{ID: p.ID, Status: status, Version: version, ErrorCode: code})
}
