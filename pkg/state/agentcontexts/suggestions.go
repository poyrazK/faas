package agentcontexts

// Suggested fixes (ADR-20261218233807 amendment 15): on request, a model of
// the account's own AI integration reads why runs of the live version failed
// and what agents could not find out, and suggests corrections. Each becomes
// a drafted proposal (§8) that is replayed on past calls (§7.1). Nothing is
// promoted without a person.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

var (
	// ErrNoEvidence means no failed run says why and no question is open.
	ErrNoEvidence = errors.New("agentcontexts: nothing to suggest fixes for")
	// ErrSuggestionRunning means the package has an unfinished request.
	ErrSuggestionRunning = errors.New("agentcontexts: a request for fixes is still running")
	// ErrSuggestionsLimit means the account made
	// api.AgentContextSuggestionsPerDay requests in 24 hours.
	ErrSuggestionsLimit = errors.New("agentcontexts: too many requests for fixes")
	// ErrPackageTooLarge means the package has more text than a model drafts on.
	ErrPackageTooLarge = errors.New("agentcontexts: the package is too large to draft on")
	// errFixTaken means another pass started or skipped the fix's test.
	errFixTaken = errors.New("agentcontexts: the fix's test is no longer waiting")
)

// ModelPrice prices a model's text tokens in millicents per million; ok is
// false when its price is not known.
type ModelPrice func(ctx context.Context, accountID, integrationID, model string) (input, output int64, ok bool)

// Suggest starts a request for fixes to a package's live version; with
// DryRun it only answers what the request would read and cost at most.
func (s *Store) Suggest(ctx context.Context, accountID, name string, req api.AgentContextSuggestionRequest, price ModelPrice) (api.AgentContextSuggestion, error) {
	if !req.Valid() {
		return api.AgentContextSuggestion{}, invalid("", "name an integration and a model; max_fixes is 1 to %d and test_calls 0 to %d",
			api.AgentContextSuggestFixesMax, api.AgentContextSuggestTestMax)
	}
	req = req.Normalized()
	model := strings.TrimSpace(req.Model)
	pkg, acct, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextSuggestion{}, err
	}
	if !pkg.LiveVersion.Valid {
		return api.AgentContextSuggestion{}, ErrNotFound
	}
	integration, err := id(req.Integration)
	if err != nil {
		return api.AgentContextSuggestion{}, ErrDraftWithUnavailable
	}
	if ok, err := s.q.IntegrationIsAI(ctx, s.pool, sqlc.IntegrationIsAIParams{ID: integration, AccountID: acct}); err != nil {
		return api.AgentContextSuggestion{}, err
	} else if !ok {
		return api.AgentContextSuggestion{}, ErrDraftWithUnavailable
	}
	files, _, err := s.versionFiles(ctx, pkg.ID, int(pkg.LiveVersion.Int32))
	if err != nil {
		return api.AgentContextSuggestion{}, err
	}
	size := 0
	for body := range maps.Values(files) {
		size += len(body)
	}
	if size > api.AgentContextDraftInputMaxBytes {
		return api.AgentContextSuggestion{}, ErrPackageTooLarge
	}
	evidence, unexplained, err := s.suggestEvidence(ctx, acct, pkg)
	if err != nil {
		return api.AgentContextSuggestion{}, err
	}
	if evidence.Empty() {
		return api.AgentContextSuggestion{}, ErrNoEvidence
	}
	turns, err := s.q.CapturedTurns(ctx, s.pool, sqlc.CapturedTurnsParams{AccountID: acct, PackageID: pkg.ID, Version: pkg.LiveVersion.Int32,
		Since: pgtype.Timestamptz{Time: time.Now().AddDate(0, 0, -api.OutboundAIRequestContentRetentionDays), Valid: true}, Largest: int64(*req.TestCalls)})
	if err != nil {
		return api.AgentContextSuggestion{}, err
	}
	tests := int(min(int64(*req.TestCalls), turns.Turns))
	out := api.AgentContextSuggestion{Package: pkg.Name, BaseVersion: int(pkg.LiveVersion.Int32), State: api.AgentContextSuggestionEstimate,
		Integration: idString(integration), Model: model, MaxFixes: *req.MaxFixes, TestCalls: tests,
		Failures: len(evidence.Failures), Questions: len(evidence.Topics)}
	if req.DryRun {
		out.Estimate = suggestCost(size, len(evidence.Render()), *req.MaxFixes, tests, turns)
		out.Estimate.UnexplainedFailures = unexplained
		if in, answer, ok := price(ctx, accountID, req.Integration, model); ok {
			// The replayed calls keep their own model, so they cost about
			// what they cost before.
			cost := (out.Estimate.InputTokensMax*in+out.Estimate.OutputTokensMax*answer)/1_000_000 + int64(*req.MaxFixes*tests)*turns.CostMillicents
			out.Estimate.CostMillicentsMax = &cost
		}
		return out, nil
	}
	raw, err := json.Marshal(evidence)
	if err != nil {
		return out, err
	}
	var row sqlc.AgentContextSuggestion
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		open, err := s.q.OpenSuggestion(ctx, tx, pkg.ID)
		if err != nil {
			return err
		}
		if open {
			return ErrSuggestionRunning
		}
		n, err := s.q.CountSuggestionsSince(ctx, tx, sqlc.CountSuggestionsSinceParams{AccountID: acct,
			Since: pgtype.Timestamptz{Time: time.Now().Add(-24 * time.Hour), Valid: true}})
		if err != nil {
			return err
		}
		if n >= api.AgentContextSuggestionsPerDay {
			return ErrSuggestionsLimit
		}
		row, err = s.q.InsertSuggestion(ctx, tx, sqlc.InsertSuggestionParams{AccountID: acct, PackageID: pkg.ID, BaseVersion: pkg.LiveVersion.Int32,
			IntegrationID: integration, Model: model, FixesMax: int32(*req.MaxFixes), TestSamples: int32(tests),
			Failures: int32(len(evidence.Failures)), Questions: int32(len(evidence.Topics)), Evidence: raw})
		return err
	})
	if err != nil {
		return api.AgentContextSuggestion{}, err
	}
	return suggestionView(row, pkg.Name), nil
}

// suggestEvidence reads what a request is about, and how many failed runs
// say nothing.
func (s *Store) suggestEvidence(ctx context.Context, acct pgtype.UUID, pkg sqlc.AgentContextPackage) (agentcontext.SuggestEvidence, int64, error) {
	ev := agentcontext.SuggestEvidence{Failures: []agentcontext.SuggestFailure{}, Topics: []agentcontext.SuggestTopic{}}
	failures, err := s.q.SuggestionFailures(ctx, s.pool, sqlc.SuggestionFailuresParams{AccountID: acct, PackageID: pkg.ID,
		Version: pkg.LiveVersion.Int32, Lim: api.AgentContextSuggestFailuresMax})
	if err != nil {
		return ev, 0, err
	}
	var unexplained int64
	for _, f := range failures {
		unexplained = f.Total - f.Explained
		if f.Reason != "" {
			ev.Failures = append(ev.Failures, agentcontext.SuggestFailure{Run: f.RunKey, Reason: f.Reason})
		}
	}
	needs, err := s.q.SuggestionNeeds(ctx, s.pool, sqlc.SuggestionNeedsParams{AccountID: acct, PackageID: pkg.ID, Lim: api.AgentContextSuggestTopicsMax})
	if err != nil {
		return ev, 0, err
	}
	for _, n := range needs {
		ev.Topics = append(ev.Topics, agentcontext.SuggestTopic{Key: n.TopicKey, Topic: n.Topic, Questions: n.Questions, Runs: n.RunKeys})
	}
	return ev, unexplained, nil
}

// suggestCost bounds the model's calls: one that finds the fixes, one draft
// per fix, and per fix and test call one replay and one comparison. The
// tokens are the named model's, so without the replays.
func suggestCost(packageBytes, evidenceBytes, fixes, tests int, turn sqlc.CapturedTurnsRow) *api.AgentContextSuggestionCost {
	const promptTokens, judgeTokens = 600, 128
	pkg, f, t := int64(agentcontext.EstimateTokens(packageBytes)), int64(fixes), int64(fixes*tests)
	return &api.AgentContextSuggestionCost{
		ModelCallsMax: 1 + f + 2*t,
		InputTokensMax: pkg + int64(agentcontext.EstimateTokens(evidenceBytes)) + promptTokens +
			f*(pkg+int64(agentcontext.EstimateTokens(api.AgentContextSuggestFixMaxBytes))+promptTokens) +
			t*(turn.InputTokens+2*turn.OutputTokens+promptTokens),
		OutputTokensMax: api.AgentContextSuggestOutputMaxTokens + f*api.AgentContextDraftOutputMaxTokens + t*judgeTokens,
	}
}

func suggestionView(r sqlc.AgentContextSuggestion, name string) api.AgentContextSuggestion {
	created := r.CreatedAt.Time
	out := api.AgentContextSuggestion{ID: idString(r.ID), Package: name, BaseVersion: int(r.BaseVersion), State: r.State,
		Integration: idString(r.IntegrationID), Model: r.Model, MaxFixes: int(r.FixesMax), TestCalls: int(r.TestSamples),
		Failures: int(r.Failures), Questions: int(r.Questions), ErrorCode: r.ErrorCode, CreatedAt: &created}
	if r.State == "pending" || r.State == "answered" {
		out.State = api.AgentContextSuggestionRunning
	}
	if r.FinishedAt.Valid {
		at := r.FinishedAt.Time
		out.EndedAt = &at
	}
	return out
}

// Suggestion returns a request with its proposals and their tests.
func (s *Store) Suggestion(ctx context.Context, accountID, name, suggestionID string) (api.AgentContextSuggestion, error) {
	pkg, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextSuggestion{}, err
	}
	sid, err := id(suggestionID)
	if err != nil {
		return api.AgentContextSuggestion{}, err
	}
	row, err := s.q.GetSuggestion(ctx, s.pool, sqlc.GetSuggestionParams{ID: sid, PackageID: pkg.ID})
	if err != nil {
		return api.AgentContextSuggestion{}, notFound(err)
	}
	out := suggestionView(row, name)
	fixes, err := s.q.SuggestionFixes(ctx, s.pool, sid)
	if err != nil {
		return out, err
	}
	for _, f := range fixes {
		p, err := s.q.GetProposal(ctx, s.pool, sqlc.GetProposalParams{ID: f.ProposalID, PackageID: pkg.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		} else if err != nil {
			return out, err
		}
		fix := api.AgentContextSuggestedFix{Reason: f.Reason, Runs: f.RunKeys, Topics: f.Topics, Proposal: proposalView(p, name), TestError: f.TestError}
		drafting := fix.Proposal.Status == api.AgentContextProposalDrafting || fix.Proposal.Status == api.AgentContextProposalReady
		fix.TestPending = f.TestState == "waiting" && drafting
		if err := s.addTests(ctx, &fix.Proposal, p, pkg); err != nil {
			return out, err
		}
		if f.EvaluationID.Valid {
			e, err := s.q.GetEvaluation(ctx, s.pool, sqlc.GetEvaluationParams{ID: f.EvaluationID, PackageID: pkg.ID})
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return out, err
			}
			if err == nil {
				test := evaluationView(e, name)
				fix.Test, fix.TestPending = &test, !e.FinishedAt.Valid
			}
		}
		out.Fixes = append(out.Fixes, fix)
	}
	return out, nil
}

// MaterializeSuggestions turns the fixes outboundd stored into drafting
// proposals, and starts the test of every fix whose draft is ready, up to
// limit of each. One that fails does not hold up the others.
func (s *Store) MaterializeSuggestions(ctx context.Context, limit int) (int, error) {
	ids, err := s.q.AnsweredSuggestions(ctx, s.pool, int32(limit))
	if err != nil {
		return 0, err
	}
	done := 0
	var failed []error
	count := func(err error) {
		if err != nil {
			failed = append(failed, err)
		} else {
			done++
		}
	}
	for _, sid := range ids {
		count(pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return s.proposeFixes(ctx, tx, sid) }))
	}
	waiting, err := s.q.UntestedFixes(ctx, s.pool, int32(limit))
	if err != nil {
		return done, errors.Join(append(failed, err)...)
	}
	for _, f := range waiting {
		count(s.testFix(ctx, f))
	}
	return done, errors.Join(failed...)
}

func (s *Store) proposeFixes(ctx context.Context, tx pgx.Tx, sid pgtype.UUID) error {
	row, err := s.q.LockAnsweredSuggestion(ctx, tx, sid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // Another replica has it.
	}
	if err != nil {
		return err
	}
	var fixes []agentcontext.SuggestedFix
	if err := json.Unmarshal(row.Drafts, &fixes); err != nil {
		return err
	}
	test := "waiting"
	if row.TestSamples == 0 {
		test = "skipped"
	}
	for i, f := range fixes {
		insert := sqlc.InsertProposalParams{AccountID: row.AccountID, PackageID: row.PackageID, BaseVersion: row.BaseVersion,
			Status: api.AgentContextProposalDrafting, Correction: f.Correction, Path: f.Path, DraftWith: row.IntegrationID, Model: row.Model}
		if len(f.Runs) > 0 {
			insert.RunKey = f.Runs[0]
		}
		p, err := s.q.InsertProposal(ctx, tx, insert)
		if err != nil {
			return err
		}
		if err := s.q.InsertSuggestionFix(ctx, tx, sqlc.InsertSuggestionFixParams{SuggestionID: row.ID, N: int32(i + 1), ProposalID: p.ID,
			Reason: f.Reason, RunKeys: f.Runs, Topics: f.Topics, TestState: test}); err != nil {
			return err
		}
	}
	return s.q.FinishSuggestion(ctx, tx, row.ID)
}

// testFix starts the replay of one drafted fix, or records why it cannot be
// tested. A replay swaps the pinned files and the rules, so a fix in another
// file would compare a call with itself. The fix is marked in the transaction
// that records the evaluation, so two replicas never start two.
func (s *Store) testFix(ctx context.Context, f sqlc.UntestedFixesRow) error {
	accountID := idString(f.AccountID)
	set := sqlc.SetFixTestParams{ProposalID: f.ProposalID, TestState: "skipped"}
	skip := func(code string) error {
		set.TestError = code
		_, err := s.q.SetFixTest(ctx, s.pool, set)
		return err
	}
	if f.ProposalBase != f.LiveVersion {
		return skip("agent_context_proposal_stale")
	}
	changed, err := s.injectedChanged(ctx, accountID, f.PackageName, int(f.ProposalBase), int(f.Version))
	if err == nil && !changed {
		return skip("agent_context_test_not_injected")
	}
	if err == nil {
		samples := int(f.TestSamples)
		// Automatic tests leave the customer a part of the day's evaluations.
		_, err = s.createEvaluation(ctx, accountID, f.PackageName, api.AgentContextEvaluationRequest{Version: int(f.Version),
			JudgeIntegration: idString(f.IntegrationID), JudgeModel: f.Model, SampleSize: &samples},
			api.AgentContextEvaluationsPerDay-api.AgentContextSuggestEvaluationsKept, func(tx pgx.Tx, e sqlc.AgentContextEvaluation) error {
				if e.BaseVersion != f.ProposalBase {
					return ErrProposalStale
				}
				n, err := s.q.SetFixTest(ctx, tx, sqlc.SetFixTestParams{ProposalID: f.ProposalID, TestState: "started", EvaluationID: e.ID})
				if err == nil && n == 0 {
					err = errFixTaken
				}
				return err
			})
	}
	var problem *agentcontext.Problem
	switch {
	case err == nil, errors.Is(err, errFixTaken):
		return nil
	case errors.Is(err, ErrProposalStale):
		return skip("agent_context_proposal_stale")
	case errors.Is(err, ErrEvaluationsLimit):
		return skip("agent_context_evaluations_limit")
	case errors.Is(err, ErrJudgeUnavailable):
		return skip("agent_context_judge_unavailable")
	case errors.Is(err, ErrPinnedTooLarge):
		return skip("agent_context_pinned_too_large")
	case errors.Is(err, ErrCandidateIsLive), errors.Is(err, ErrNotFound), errors.Is(err, ErrFileGone):
		return skip("agent_context_test_version_gone")
	case errors.As(err, &problem):
		// The package cannot be resolved, such as when one it requires was
		// deleted. Trying again would not help.
		return skip(problem.Code)
	}
	return err
}

// injectedChanged reports whether two versions can inject different text: in
// a pinned file, or in a rule for the calls it matches.
func (s *Store) injectedChanged(ctx context.Context, accountID, name string, from, to int) (bool, error) {
	texts := func(version int) (map[string]string, error) {
		res, files, err := s.Pinned(ctx, accountID, name, version)
		if err != nil {
			return nil, err
		}
		rules, _, err := s.RuleFiles(ctx, accountID, res)
		for _, r := range rules {
			files = append(files, r.PinnedFile)
		}
		out := make(map[string]string, len(files))
		for _, f := range files {
			out[f.Package+"/"+f.Path] = string(f.Text)
		}
		return out, err
	}
	before, err := texts(from)
	if err != nil {
		return false, err
	}
	after, err := texts(to)
	return !maps.Equal(before, after), err
}

// RedraftProposal drafts a proposal's correction again on the version that
// is live now, for one that failed or that the live version overtook. The
// old proposal is discarded.
func (s *Store) RedraftProposal(ctx context.Context, accountID, name, proposalID string) (api.AgentContextProposal, error) {
	old, _, err := s.proposal(ctx, accountID, name, proposalID)
	if err != nil {
		return api.AgentContextProposal{}, err
	}
	var out api.AgentContextProposal
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		pkg, err := s.q.PackageByName(ctx, tx, sqlc.PackageByNameParams{AccountID: acct, Name: name})
		if err != nil {
			return notFound(err)
		}
		if old, err = s.q.GetProposal(ctx, tx, sqlc.GetProposalParams{ID: old.ID, PackageID: pkg.ID}); err != nil {
			return notFound(err)
		}
		stale := old.Status == api.AgentContextProposalReady && pkg.LiveVersion.Int32 != old.BaseVersion
		if !pkg.LiveVersion.Valid || !old.DraftWith.Valid || old.Status != api.AgentContextProposalFailed && !stale {
			return ErrProposalState
		}
		n, err := s.q.CountPendingProposals(ctx, tx, acct)
		if err != nil {
			return err
		}
		if n >= api.AgentContextProposalsPendingMax {
			return ErrProposalsLimit
		}
		row, err := s.q.InsertProposal(ctx, tx, sqlc.InsertProposalParams{AccountID: acct, PackageID: pkg.ID, BaseVersion: pkg.LiveVersion.Int32,
			Status: api.AgentContextProposalDrafting, RunKey: old.RunKey, Correction: old.Correction, Path: old.Path, DraftWith: old.DraftWith, Model: old.Model})
		if err != nil {
			return err
		}
		if err := s.q.MoveFix(ctx, tx, sqlc.MoveFixParams{ProposalID: row.ID, OldProposalID: old.ID}); err != nil {
			return err
		}
		out = proposalView(row, name)
		_, err = s.q.SetProposalStatus(ctx, tx, sqlc.SetProposalStatusParams{ID: old.ID, Status: api.AgentContextProposalDiscarded, ErrorCode: old.ErrorCode})
		return err
	})
	return out, err
}

// answerFixTopics marks the questions a promoted fix was about answered, so
// the next request does not read them again. Runs of other packages keep
// theirs: those packages did not get the fix.
func (s *Store) answerFixTopics(ctx context.Context, tx pgx.Tx, p sqlc.AgentContextProposal, name string) error {
	fix, err := s.q.ProposalFix(ctx, tx, p.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, topic := range fix.Topics {
		if _, err := s.q.AnswerPackageNeeds(ctx, tx, sqlc.AnswerPackageNeedsParams{AccountID: p.AccountID, PackageID: p.PackageID, TopicKey: topic, AnswerPackage: name,
			AnswerVersion: p.Version.Int32, AnswerPath: p.Path}); err != nil {
			return err
		}
	}
	return nil
}
