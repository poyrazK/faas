package agentcontexts

// Checks on pull requests that change a package (ADR-20261218233807
// amendment 11). A check runs the source's suite on two versions of a scratch
// package: the package at the merge base and at the pull request's commit.
// apid writes checks; githubd delivers them and writes only their delivery
// columns.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

func checkView(r sqlc.AgentContextCheck, result bool) (api.AgentContextCheck, error) {
	out := api.AgentContextCheck{ID: idString(r.ID), Package: r.Package, Repository: r.Repository, PullRequest: int(r.PrNumber),
		Commit: r.CommitSha, State: r.State, Conclusion: r.Conclusion, Title: r.Title, Summary: r.Summary, CostMillicents: r.CostMillicents,
		CreatedAt: r.CreatedAt.Time, FinishedAt: timePtr(r.FinishedAt)}
	if result && len(r.Result) > 0 {
		if err := json.Unmarshal(r.Result, &out.Result); err != nil {
			return out, fmt.Errorf("decode check %s result: %w", out.ID, err)
		}
	}
	return out, nil
}

// PutChecks turns on or replaces the checks of a package that follows a
// branch. The caller has checked the suite's checkpoint or agent. Checks that
// run keep the settings they started with.
func (s *Store) PutChecks(ctx context.Context, accountID, name string, req api.PutAgentContextChecksRequest) (api.AgentContextChecks, error) {
	if p := req.Problem(); p != "" {
		return api.AgentContextChecks{}, invalid("", "%s", p)
	}
	if _, err := s.planSuite(ctx, accountID, req.Suite); err != nil {
		return api.AgentContextChecks{}, err
	}
	raw, err := json.Marshal(req.Normalized())
	if err != nil {
		return api.AgentContextChecks{}, fmt.Errorf("encode check settings: %w", err)
	}
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error { return s.setChecks(ctx, tx, acct, name, raw) })
	if err != nil {
		return api.AgentContextChecks{}, err
	}
	return s.Checks(ctx, accountID, name)
}

func (s *Store) setChecks(ctx context.Context, tx pgx.Tx, acct pgtype.UUID, name string, raw []byte) error {
	n, err := s.q.SetGitChecks(ctx, tx, sqlc.SetGitChecksParams{AccountID: acct, Name: name, Checks: raw})
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// DeleteChecks turns a package's checks off and cancels those that run.
func (s *Store) DeleteChecks(ctx context.Context, accountID, name string) error {
	return s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		if err := s.setChecks(ctx, tx, acct, name, nil); err != nil {
			return err
		}
		return s.cancelChecks(ctx, tx, acct, name, 0, "Checks were turned off for the package.")
	})
}

// Checks returns a package's check settings and newest checks.
func (s *Store) Checks(ctx context.Context, accountID, name string) (api.AgentContextChecks, error) {
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextChecks{}, err
	}
	raw, err := s.q.GitChecks(ctx, s.pool, sqlc.GitChecksParams{AccountID: acct, Name: name})
	if err != nil {
		return api.AgentContextChecks{}, notFound(err)
	}
	out := api.AgentContextChecks{Package: name, Checks: []api.AgentContextCheck{}}
	if len(raw) > 0 {
		var settings api.PutAgentContextChecksRequest
		if err := json.Unmarshal(raw, &settings); err != nil {
			return out, fmt.Errorf("decode check settings of %s: %w", name, err)
		}
		out.Enabled, out.Suite, out.MaxCostMillicents = true, &settings.Suite, settings.MaxCostMillicents
	}
	if !out.Enabled {
		tests, err := s.Tests(ctx, accountID, name)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return out, err
		}
		if tests.Automatic {
			out.Enabled, out.FromTests, out.Suite, out.MaxCostMillicents = true, true, tests.Suite, tests.MaxCostMillicents
		}
	}
	rows, err := s.q.ListChecks(ctx, s.pool, sqlc.ListChecksParams{AccountID: acct, Package: name, Lim: api.AgentContextChecksListMax})
	if err != nil {
		return out, err
	}
	for _, r := range rows {
		v, err := checkView(r, false)
		if err != nil {
			return out, err
		}
		out.Checks = append(out.Checks, v)
	}
	return out, nil
}

// Check returns one check with its result.
func (s *Store) Check(ctx context.Context, accountID, name, checkID string) (api.AgentContextCheck, error) {
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextCheck{}, err
	}
	cid, err := id(checkID)
	if err != nil {
		return api.AgentContextCheck{}, ErrNotFound
	}
	row, err := s.q.GetCheck(ctx, s.pool, sqlc.GetCheckParams{AccountID: acct, Package: name, ID: cid})
	if err != nil {
		return api.AgentContextCheck{}, notFound(err)
	}
	return checkView(row, true)
}

// PullRequestPackage is the package on both sides of a pull request. Before
// is nil when the branch has no package to compare with. Problem says why
// merging would store nothing; After is nil then.
type PullRequestPackage struct {
	Before, After *agentcontext.Bundle
	Problem       *agentcontext.Problem
}

func (p PullRequestPackage) digest(plan suitePlan) (string, error) {
	in := struct {
		Before, After string
		Suite         api.AgentContextSuiteRequest
		// A suite of test cases also depends on the agent's release.
		AgentVersion int             `json:",omitempty"`
		Cases        []api.AgentTest `json:",omitempty"`
	}{Suite: plan.req, Cases: plan.spec.Cases}
	if len(in.Cases) > 0 {
		in.AgentVersion = plan.spec.AgentVersion
	}
	if p.Before != nil {
		in.Before = p.Before.Digest
	}
	if p.After != nil {
		in.After = p.After.Digest
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return "", fmt.Errorf("encode check inputs: %w", err)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// RequestCheck brings the check of a pull request to the commit w names. It
// does nothing when the package has no checks or the commit has one. A newer
// commit replaces a check that runs, unless the package is the same: then the
// suite goes on for the newer commit, or its verdict is given again.
func (s *Store) RequestCheck(ctx context.Context, w GitSyncWork, p PullRequestPackage) error {
	settings, err := s.Checks(ctx, w.AccountID, w.Source.Package)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrGitSyncLost // The package stopped following the branch.
		}
		return err
	}
	var plan suitePlan
	var unplanned string
	if settings.Enabled {
		plan, err = s.planSuite(ctx, w.AccountID, *settings.Suite)
		plan.maxCost = settings.MaxCostMillicents
		var invalidSuite *agentcontext.Problem
		switch {
		case errors.Is(err, ErrSuiteAgent):
			unplanned = "The hosted agent of the tests is gone or not released."
		case errors.Is(err, ErrNoCases):
			unplanned = "The hosted agent of the tests has no required test case."
		case errors.As(err, &invalidSuite):
			unplanned = "The hosted agent of the tests has more test cases than a suite runs."
		case err != nil:
			return err
		}
	}
	return s.write(ctx, w.AccountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		held, err := s.q.HeldPullRequestSync(ctx, tx, sqlc.HeldPullRequestSyncParams{AccountID: acct, Name: w.Source.Package,
			PrNumber: int32(w.PullRequest), Owner: w.owner})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGitSyncLost
		}
		if err != nil {
			return err
		}
		if !settings.Enabled {
			return nil
		}
		src := held.AgentContextGitSource
		inputs, err := p.digest(plan)
		if err != nil {
			return err
		}
		last, err := s.q.LatestCheck(ctx, tx, sqlc.LatestCheckParams{AccountID: acct, Package: src.Name, PrNumber: int32(w.PullRequest)})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if last.CommitSha == w.Commit && last.InputsDigest == inputs && last.Conclusion != api.AgentContextCheckCancelled {
			return nil
		}
		if last.State == api.AgentContextCheckRunning && last.InputsDigest == inputs {
			return s.moveCheck(ctx, tx, last, w.Commit, plan.maxCost)
		}
		if err := s.cancelChecks(ctx, tx, acct, src.Name, w.PullRequest, "A newer commit or new check settings replaced this check."); err != nil {
			return err
		}
		c := sqlc.InsertCheckParams{AccountID: acct, Package: src.Name, InstallationID: src.InstallationID, Repository: src.Repository,
			PrNumber: int32(w.PullRequest), CommitSha: w.Commit, InputsDigest: inputs, MaxCostMillicents: plan.maxCost}
		if err := s.fillCheck(ctx, tx, w, p, plan, unplanned, &c); err != nil {
			return err
		}
		return s.q.InsertCheck(ctx, tx, c)
	})
}

// errCheckEnded is a check that got its verdict while a commit was taking it
// over. The sync is tried again and finds the verdict.
var errCheckEnded = errors.New("agentcontexts: the pull request check ended while a newer commit took it over")

// moveCheck lets the suite of a running check go on for a newer commit with
// the same package. The older commit's check ends, because GitHub shows a
// check only on the commit it was made for.
func (s *Store) moveCheck(ctx context.Context, tx pgx.Tx, c sqlc.AgentContextCheck, commit string, maxCost int64) error {
	t := agentcontext.CheckEnded(c.Package, "Continued on a newer commit", "A newer commit has the same package, so its check goes on with this evaluation.")
	n, err := s.q.FinishCheck(ctx, tx, sqlc.FinishCheckParams{ID: c.ID, Conclusion: api.AgentContextCheckCancelled, Title: t.Title, Summary: t.Summary})
	if err != nil {
		return err
	}
	if n == 0 {
		return errCheckEnded
	}
	return s.q.InsertCheck(ctx, tx, sqlc.InsertCheckParams{AccountID: c.AccountID, Package: c.Package, InstallationID: c.InstallationID,
		Repository: c.Repository, PrNumber: c.PrNumber, CommitSha: commit, InputsDigest: c.InputsDigest, MaxCostMillicents: maxCost,
		ScratchPackageID: c.ScratchPackageID, SuiteID: c.SuiteID, State: c.State, Title: c.Title, Summary: c.Summary})
}

// fillCheck decides what a new check says: a verdict at once, or a suite.
// unplanned says why its suite cannot run.
func (s *Store) fillCheck(ctx context.Context, tx pgx.Tx, w GitSyncWork, p PullRequestPackage, plan suitePlan, unplanned string, c *sqlc.InsertCheckParams) error {
	end := func(conclusion string, t agentcontext.CheckText) {
		c.State, c.Conclusion, c.Title, c.Summary = api.AgentContextCheckDone, conclusion, t.Title, t.Summary
	}
	neutral := func(title, why string) error {
		end(api.AgentContextCheckNeutral, agentcontext.CheckEnded(c.Package, title, why))
		return nil
	}
	switch {
	case p.Problem != nil:
		end(api.AgentContextCheckFailure, agentcontext.CheckInvalid(c.Package, p.Problem))
		return nil //nolint:nilerr // an invalid package fails its check, not the worker
	case p.Before == nil:
		return neutral("Nothing to compare with", "The branch has no valid package yet, so there is nothing to compare with.")
	case p.After == nil || agentcontext.CompareBundles(*p.Before, *p.After).Empty():
		return neutral("The package does not change", "This pull request no longer changes the package.")
	case unplanned != "":
		return neutral("The tests cannot run", unplanned)
	}
	same, err := s.q.CheckWithInputs(ctx, tx, sqlc.CheckWithInputsParams{AccountID: c.AccountID, Package: c.Package, PrNumber: c.PrNumber, InputsDigest: c.InputsDigest})
	if err == nil {
		c.State, c.Conclusion, c.Title, c.Summary, c.Result = api.AgentContextCheckDone, same.Conclusion, same.Title, same.Summary, same.Result
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	spent, err := s.q.ChecksCost(ctx, tx, sqlc.ChecksCostParams{AccountID: c.AccountID, Package: c.Package, PrNumber: c.PrNumber})
	if err != nil {
		return err
	}
	if spent >= plan.maxCost {
		return neutral(checkSpentTitle, checkSpentWhy)
	}
	n, err := s.q.CountCheckSuitesSince(ctx, tx, sqlc.CountCheckSuitesSinceParams{AccountID: c.AccountID,
		Since: pgtype.Timestamptz{Time: time.Now().Add(-24 * time.Hour), Valid: true}})
	if err != nil {
		return err
	}
	if n >= api.AgentContextChecksPerDay {
		return neutral("Daily limit reached", fmt.Sprintf("The account started %d checks in the last 24 hours, the most allowed. A later commit is checked again.", n))
	}
	err = pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error { return s.startCheckSuite(ctx, tx, w, p, plan, c) })
	if errors.Is(err, ErrStorageLimit) {
		return neutral("Storage limit reached", "The plan's agent context storage has no room for the package of this pull request.")
	}
	return err
}

const (
	checkSpentTitle = "Spending limit reached"
	checkSpentWhy   = "The checks of this pull request used the model cost its owner allows, so there is no verdict."
)

// startCheckSuite stores both bundles as versions 1 (live) and 2 of a new
// scratch package and queues the suite on them.
func (s *Store) startCheckSuite(ctx context.Context, tx pgx.Tx, w GitSyncWork, p PullRequestPackage, plan suitePlan, c *sqlc.InsertCheckParams) error {
	u := uuid.New()
	name := "pr-check-" + hex.EncodeToString(u[:])
	pkg, err := s.q.InsertCheckPackage(ctx, tx, sqlc.InsertCheckPackageParams{AccountID: c.AccountID, Name: name, CheckOf: c.Package,
		Description: clip(fmt.Sprintf("Check of %s, pull request %d", c.Package, w.PullRequest), 280)})
	if err != nil {
		return err
	}
	for _, b := range []agentcontext.Bundle{*p.Before, *p.After} {
		b.Manifest.Name = name
		if _, err := s.push(ctx, tx, c.AccountID, w.Plan, b, "", false); err != nil {
			return err
		}
	}
	plan.maxCost = 0 // The check has the limit, for all of the pull request.
	row, err := s.insertSuite(ctx, tx, c.AccountID, pkg.ID, 1, 2, plan)
	if err != nil {
		return err
	}
	text := agentcontext.CheckStarted(c.Package, len(plan.spec.Tasks), *plan.req.Trials)
	c.State, c.Title, c.Summary, c.ScratchPackageID, c.SuiteID = api.AgentContextCheckRunning, text.Title, text.Summary, pkg.ID, row.ID
	return nil
}

// CancelPullRequestChecks ends the running check of a pull request that was
// closed or now merges into another branch.
func (s *Store) CancelPullRequestChecks(ctx context.Context, w GitSyncWork) error {
	return s.write(ctx, w.AccountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		return s.cancelChecks(ctx, tx, acct, w.Source.Package, w.PullRequest, "The pull request was closed or merges into another branch now.")
	})
}

// cancelChecks ends a package's running checks, those of one pull request or
// (0) of all, and asks their suites to stop.
func (s *Store) cancelChecks(ctx context.Context, tx pgx.Tx, acct pgtype.UUID, name string, pullRequest int, why string) error {
	rows, err := s.q.RunningChecksOf(ctx, tx, sqlc.RunningChecksOfParams{AccountID: acct, Package: name, PrNumber: int32(pullRequest)})
	if err != nil {
		return err
	}
	for _, c := range rows {
		if err := s.stopCheck(ctx, tx, c, api.AgentContextCheckCancelled, agentcontext.CheckEnded(name, "Cancelled", why)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) stopCheck(ctx context.Context, tx pgx.Tx, c sqlc.AgentContextCheck, conclusion string, t agentcontext.CheckText) error {
	if _, err := s.q.FinishCheck(ctx, tx, sqlc.FinishCheckParams{ID: c.ID, Conclusion: conclusion, Title: t.Title, Summary: t.Summary}); err != nil {
		return err
	}
	return s.stopSuite(ctx, tx, c.SuiteID, c.ScratchPackageID)
}

// AdvanceChecks gives checks whose suite ended their verdict, stops those
// over their spending limit and removes scratch packages nothing uses.
func (s *Store) AdvanceChecks(ctx context.Context) error {
	if err := s.q.RefreshCheckCosts(ctx, s.pool); err != nil {
		return fmt.Errorf("add up check costs: %w", err)
	}
	var errs []error
	for after := (pgtype.UUID{Valid: true}); ; {
		rows, err := s.q.RunningChecks(ctx, s.pool, sqlc.RunningChecksParams{After: after, Lim: api.AgentContextCheckBatch})
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		for _, c := range rows {
			if err := s.advanceCheck(ctx, c); err != nil {
				errs = append(errs, fmt.Errorf("check %s: %w", idString(c.ID), err))
			}
			after = c.ID
		}
		if len(rows) < api.AgentContextCheckBatch {
			break
		}
	}
	return errors.Join(append(errs, s.deleteCheckPackages(ctx))...)
}

func (s *Store) advanceCheck(ctx context.Context, c sqlc.AgentContextCheck) error {
	name := c.Package
	row, err := s.q.SuiteByID(ctx, s.pool, c.SuiteID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.finishCheck(ctx, c, api.AgentContextCheckNeutral, agentcontext.CheckEnded(name, "No result", "The check's evaluation was deleted."), nil)
	}
	if err != nil {
		return err
	}
	if row.State == api.AgentContextSuitePending || row.State == api.AgentContextSuiteRunning {
		spent, err := s.q.ChecksCost(ctx, s.pool, sqlc.ChecksCostParams{AccountID: c.AccountID, Package: name, PrNumber: c.PrNumber})
		if err != nil || spent < c.MaxCostMillicents {
			return err
		}
		return s.write(ctx, idString(c.AccountID), func(tx pgx.Tx, _ pgtype.UUID) error {
			return s.stopCheck(ctx, tx, c, api.AgentContextCheckNeutral, agentcontext.CheckEnded(name, checkSpentTitle, checkSpentWhy))
		})
	}
	suite, err := s.suiteWithTrials(ctx, row, name)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(suite)
	if err != nil {
		return fmt.Errorf("encode result: %w", err)
	}
	conclusion, text := api.AgentContextCheckNeutral, agentcontext.CheckEnded(name, "No result",
		"No trial of one side passed or failed, so there is no verdict. A later commit is checked again.")
	switch {
	case suite.State == api.AgentContextSuiteCancelled:
		conclusion, text = api.AgentContextCheckCancelled, agentcontext.CheckEnded(name, "Cancelled", "The check's evaluation was cancelled.")
	case suite.Pass != nil:
		conclusion, text = api.AgentContextCheckFailure, agentcontext.CheckResult(name, suite)
		if *suite.Pass {
			conclusion = api.AgentContextCheckSuccess
		}
	}
	return s.finishCheck(ctx, c, conclusion, text.WithCheckID(name, idString(c.ID)), raw)
}

func (s *Store) finishCheck(ctx context.Context, c sqlc.AgentContextCheck, conclusion string, t agentcontext.CheckText, result []byte) error {
	_, err := s.q.FinishCheck(ctx, s.pool, sqlc.FinishCheckParams{ID: c.ID, Conclusion: conclusion, Title: t.Title, Summary: t.Summary, Result: result})
	return err
}

func (s *Store) deleteCheckPackages(ctx context.Context) error {
	rows, err := s.q.UnusedCheckPackages(ctx, s.pool, api.AgentContextCheckBatch)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range rows {
		if err := s.Delete(ctx, idString(p.AccountID), p.Name); err != nil && !errors.Is(err, ErrNotFound) {
			errs = append(errs, fmt.Errorf("delete scratch package %s: %w", p.Name, err))
		}
	}
	return errors.Join(errs...)
}

// SweepChecks removes finished checks past their retention.
func (s *Store) SweepChecks(ctx context.Context, now time.Time, batch int) (int64, error) {
	return s.q.SweepChecks(ctx, s.pool, sqlc.SweepChecksParams{Batch: int32(batch),
		Cutoff: pgtype.Timestamptz{Time: now.AddDate(0, 0, -api.AgentContextCheckRetentionDays), Valid: true}})
}

// CheckDelivery is a check whose newest state GitHub does not have yet.
type CheckDelivery struct {
	Check          api.AgentContextCheck
	InstallationID int64
	CheckRunID     int64
	Attempts       int

	id  pgtype.UUID
	seq int64
}

// ClaimCheckDelivery leases one undelivered check to githubd. ErrNotFound
// means none is due.
func (s *Store) ClaimCheckDelivery(ctx context.Context) (CheckDelivery, error) {
	row, err := s.q.ClaimCheckDelivery(ctx, s.pool, api.AgentContextCheckDeliveryLeaseSeconds)
	if err != nil {
		return CheckDelivery{}, notFound(err)
	}
	view, err := checkView(row, false)
	return CheckDelivery{Check: view, InstallationID: row.InstallationID, CheckRunID: row.CheckRunID, Attempts: int(row.DeliveryAttempts), id: row.ID, seq: row.Seq}, err
}

// SaveCheckDelivery records that GitHub has the claimed state, or that it is
// not sent again.
func (s *Store) SaveCheckDelivery(ctx context.Context, d CheckDelivery) error {
	return s.q.SaveCheckDelivery(ctx, s.pool, sqlc.SaveCheckDeliveryParams{ID: d.id, CheckRunID: d.CheckRunID, DeliveredSeq: d.seq})
}

// DelayCheckDelivery leaves a refused state for later.
func (s *Store) DelayCheckDelivery(ctx context.Context, d CheckDelivery, delay time.Duration) error {
	return s.q.DelayCheckDelivery(ctx, s.pool, sqlc.DelayCheckDeliveryParams{ID: d.id, Seq: d.seq, DelaySeconds: int32(delay / time.Second)})
}
