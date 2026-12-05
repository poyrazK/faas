package state

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrReleaseEventHandlerCheckRequired = errors.New("the candidate's event handler check must pass before promotion")

var ErrProjectEventWatchRollbackPolicy = errors.New("project release members require on_breach: alert for event loss and execution watches")

func checkProjectReleaseEventPolicies(ctx context.Context, tx pgx.Tx, deploymentID string) error {
	q := sqlc.New()
	id := mustPgUUID(deploymentID)
	passed, err := q.CheckReleaseEventHandlerPromotion(ctx, tx, id)
	if err != nil {
		return err
	}
	if !passed.Bool {
		return ErrReleaseEventHandlerCheckRequired
	}
	rollback, err := q.HasReleaseEventWatchRollbackPolicy(ctx, tx, id)
	if err != nil {
		return err
	}
	if rollback {
		return ErrProjectEventWatchRollbackPolicy
	}
	return nil
}

type ReleaseEventHandlerCheckStore interface {
	ReadReleaseEventHandlerCheck(context.Context, string) (*api.ReleaseEventHandlerCheck, error)
	StartReleaseEventHandlerCheck(context.Context, string, string, string, ...string) (*api.ReleaseEventHandlerCheck, error)
	DueReleaseEventHandlerChecks(context.Context, int) ([]string, error)
	SampleReleaseEventHandlerCheck(context.Context, string) error
}

func releaseEventHandlerCheckProjection(row sqlc.ReleaseEventHandlerCheck) (*api.ReleaseEventHandlerCheck, error) {
	var policy api.ReleaseEventHandlerCheckPolicy
	if err := json.Unmarshal(row.Policy, &policy); err != nil {
		return nil, err
	}
	out := &api.ReleaseEventHandlerCheck{DeploymentID: uuidString(row.DeploymentID), FixturesSHA256: row.FixturesSha256,
		Status: row.Status, Code: row.Code, StartedAt: timestamptzToTimePtr(row.StartedAt), DeadlineAt: timestamptzToTimePtr(row.DeadlineAt),
		FinishedAt: timestamptzToTimePtr(row.FinishedAt), Fixtures: []api.ReleaseEventHandlerResult{}, Subscriber: policy.Subscriber}
	if len(row.Artifact) != 0 {
		out.ArtifactSHA256 = fmt.Sprintf("%x", sha256.Sum256(row.Artifact))
	}
	if err := json.Unmarshal(row.Results, &out.Fixtures); err != nil {
		return nil, err
	}
	if len(out.Fixtures) == 0 {
		for _, fixture := range policy.Fixtures {
			out.Fixtures = append(out.Fixtures, api.ReleaseEventHandlerResult{
				Name: fixture.Name, Status: "pending", EventAssertion: pendingReleaseEventHandlerOutput(fixture.ExpectEvent),
				Delivery: pendingReleaseEventHandlerDelivery(policy.Subscriber, fixture.ExpectEvent != nil),
			})
		}
	}
	return out, nil
}

func (s *PgStore) ReadReleaseEventHandlerCheck(ctx context.Context, deploymentID string) (*api.ReleaseEventHandlerCheck, error) {
	if uuid.Validate(deploymentID) != nil {
		return nil, ErrInvalidArgument
	}
	row, err := sqlc.New().ReadReleaseEventHandlerCheck(ctx, s.pool, mustPgUUID(deploymentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return releaseEventHandlerCheckProjection(row)
}

func (s *PgStore) StartReleaseEventHandlerCheck(ctx context.Context, accountID, deploymentID, sandboxAppID string, subscriberAppIDs ...string) (*api.ReleaseEventHandlerCheck, error) {
	if len(subscriberAppIDs) > 1 {
		return nil, ErrInvalidArgument
	}
	for _, id := range append([]string{accountID, deploymentID, sandboxAppID}, subscriberAppIDs...) {
		if uuid.Validate(id) != nil {
			return nil, ErrInvalidArgument
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	row, err := q.LockReleaseEventHandlerCheck(ctx, tx, mustPgUUID(deploymentID))
	if err != nil {
		return nil, mapErr(err)
	}
	d, err := deploymentByIDDB(ctx, tx, deploymentID)
	if err != nil {
		return nil, err
	}
	if _, err := q.LockSnapshotPublicationApp(ctx, tx, sqlc.LockSnapshotPublicationAppParams{AppID: mustPgUUID(d.AppID), AccountID: mustPgUUID(accountID)}); err != nil {
		return nil, mapErr(err)
	}
	if row.Status != "pending" {
		return releaseEventHandlerCheckProjection(row)
	}
	row, err = startReleaseEventHandlerSandbox(ctx, tx, q, row, accountID, sandboxAppID, subscriberAppIDs)
	if err != nil {
		return nil, err
	}
	out, err := releaseEventHandlerCheckProjection(row)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit(ctx)
}

func startReleaseEventHandlerSandbox(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, check sqlc.ReleaseEventHandlerCheck, accountID, appID string, subscriberAppIDs []string) (sqlc.ReleaseEventHandlerCheck, error) {
	var policy api.ReleaseEventHandlerCheckPolicy
	if err := json.Unmarshal(check.Policy, &policy); err != nil {
		return check, err
	}
	if err := policy.Validate(); err != nil {
		return check, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if (policy.Subscriber != nil) != (len(subscriberAppIDs) == 1) {
		return check, ErrConflict
	}
	for _, f := range policy.Fixtures {
		if err := handlerFixtureEnvelope(f, "validation", accountID, time.Now().UTC()).Validate(); err != nil {
			return check, fmt.Errorf("%w: fixture %s: %w", ErrInvalidArgument, f.Name, err)
		}
		if e := f.ExpectEvent; e != nil {
			output := eventcontract.Envelope{ID: "validation", Source: e.Source, Type: e.Type, Data: json.RawMessage(e.Data)}
			if _, err := output.Normalize(accountID, time.Now()); err != nil {
				return check, fmt.Errorf("%w: fixture %s expect_event: %w", ErrInvalidArgument, f.Name, err)
			}
		}
	}
	run := strings.ReplaceAll(uuidString(check.DeploymentID), "-", "")
	host := mustPgUUID(appID)
	account := mustPgUUID(accountID)
	sandbox, err := cloneReleaseEventHandlerSandbox(ctx, tx, q, check.DeploymentID, host, account, run, true)
	if err != nil {
		return check, err
	}
	if policy.Subscriber != nil {
		source, subscriber := mustPgUUID(policy.Subscriber.DeploymentID), mustPgUUID(subscriberAppIDs[0])
		copy, err := cloneReleaseEventHandlerSandbox(ctx, tx, q, source, subscriber, account, run, false)
		if err != nil {
			return check, err
		}
		if _, err := q.SaveReleaseEventHandlerSubscriber(ctx, tx, sqlc.SaveReleaseEventHandlerSubscriberParams{
			DeploymentID: check.DeploymentID, SandboxDeploymentID: copy,
		}); errors.Is(err, pgx.ErrNoRows) {
			return check, ErrConflict
		} else if err != nil {
			return check, mapErr(err)
		}
	}
	if policy.TimeoutSeconds == 0 {
		policy.TimeoutSeconds = api.ReleaseEventHandlerCheckTimeoutDefault
	}
	check, err = q.StartReleaseEventHandlerCheck(ctx, tx, sqlc.StartReleaseEventHandlerCheckParams{
		DeploymentID: check.DeploymentID, SandboxAppID: host, SandboxDeploymentID: sandbox, TimeoutSeconds: int32(policy.TimeoutSeconds),
	})
	return check, err
}

func cloneReleaseEventHandlerSandbox(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, source, app, account pgtype.UUID, run string, stagedOnly bool) (pgtype.UUID, error) {
	if _, err := q.LockSnapshotPublicationApp(ctx, tx, sqlc.LockSnapshotPublicationAppParams{AppID: app, AccountID: account}); err != nil {
		return pgtype.UUID{}, mapErr(err)
	}
	if err := requireDeploymentLayerArtifactsTx(ctx, tx, uuidString(source)); err != nil {
		return pgtype.UUID{}, err
	}
	sandbox, err := q.CreateReleaseEventHandlerSandbox(ctx, tx, sqlc.CreateReleaseEventHandlerSandboxParams{
		DeploymentID: source, SandboxAppID: app, AccountID: account, RunID: run, StagedOnly: stagedOnly,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, ErrConflict
	}
	if err != nil {
		return pgtype.UUID{}, mapErr(err)
	}
	return sandbox, q.NotifyReleaseEventHandlerSandboxPrime(ctx, tx, sqlc.NotifyReleaseEventHandlerSandboxPrimeParams{AppID: app, DeploymentID: sandbox})
}
func (s *PgStore) DueReleaseEventHandlerChecks(ctx context.Context, limit int) ([]string, error) {
	ids, err := sqlc.New().DueReleaseEventHandlerChecks(ctx, s.pool, int32(limit))
	return pgUUIDStrings(ids), err
}

func (s *PgStore) SampleReleaseEventHandlerCheck(ctx context.Context, deploymentID string) error {
	if uuid.Validate(deploymentID) != nil {
		return ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	id := mustPgUUID(deploymentID)
	check, err := q.LockReleaseEventHandlerCheck(ctx, tx, id)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && check.Status != "running" {
		return nil
	}
	if err != nil {
		return err
	}
	fixtures, status, code, err := sampleReleaseEventHandlerSandbox(ctx, tx, q, check)
	if err != nil {
		return err
	}
	result, err := json.Marshal(fixtures)
	if err != nil {
		return err
	}
	if _, err := q.SaveReleaseEventHandlerCheck(ctx, tx, sqlc.SaveReleaseEventHandlerCheckParams{
		DeploymentID: id, Status: status, Code: code, Results: result,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func sampleReleaseEventHandlerSandbox(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, check sqlc.ReleaseEventHandlerCheck) ([]api.ReleaseEventHandlerResult, string, string, error) {
	results := []api.ReleaseEventHandlerResult{}
	sandbox, err := q.ReadReleaseEventHandlerSandboxState(ctx, tx, check.DeploymentID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && (!sandbox.Valid || sandbox.Status == "failed" || sandbox.Status == "cancelled" || sandbox.Status == "superseded") {
		return results, "failed", "sandbox_unavailable", nil
	}
	if err != nil {
		return nil, "", "", err
	}
	var policy api.ReleaseEventHandlerCheckPolicy
	if err := json.Unmarshal(check.Policy, &policy); err != nil {
		return nil, "", "", err
	}
	var subscriber *sqlc.ReadReleaseEventHandlerSubscriberRow
	if policy.Subscriber != nil {
		row, err := q.ReadReleaseEventHandlerSubscriber(ctx, tx, check.DeploymentID)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (!row.Valid || row.Status == "failed" || row.Status == "cancelled" || row.Status == "superseded") {
			report, projectionErr := releaseEventHandlerCheckProjection(check)
			if projectionErr != nil {
				return nil, "", "", projectionErr
			}
			for i := range report.Fixtures {
				out := &report.Fixtures[i]
				if out.Delivery != nil {
					out.Delivery.Stage, out.Delivery.Status, out.Delivery.Code = "execution", "failed", "subscriber_unavailable"
					out.Status, out.Code = "failed", "subscriber_unavailable"
				}
			}
			return report.Fixtures, "failed", "subscriber_unavailable", nil
		}
		if err != nil {
			return nil, "", "", err
		}
		subscriber = &row
	}
	outputs := map[string]*api.ReleaseEventHandlerEventEvidence{}
	for _, fixture := range policy.Fixtures {
		if evidence := pendingReleaseEventHandlerOutput(fixture.ExpectEvent); evidence != nil {
			outputs[fixture.Name] = evidence
		}
	}
	var capture sqlc.ScenarioEventCaptureStateRow
	account := uuidString(sandbox.AccountID)
	run := strings.ReplaceAll(uuidString(check.DeploymentID), "-", "")
	if len(outputs) > 0 {
		if err := q.LockScenarioActionRun(ctx, tx, sqlc.LockScenarioActionRunParams{AccountID: account, RunID: run}); err != nil {
			return nil, "", "", err
		}
		capture, err = q.ScenarioEventCaptureState(ctx, tx, sqlc.ScenarioEventCaptureStateParams{AccountID: account, RunID: run})
		if err != nil {
			return nil, "", "", err
		}
		if capture.Sealed {
			return results, "failed", "event_evidence_incomplete", nil
		}
	}
	rows, err := q.ReleaseEventHandlerFixtureProgress(ctx, tx, check.DeploymentID)
	if err != nil {
		return nil, "", "", err
	}
	if len(rows) > 0 {
		results, status, code := releaseEventHandlerFixtureVerdict(rows)
		for i := range results {
			result := &results[i]
			result.EventAssertion = outputs[result.Name]
			result.Delivery = pendingReleaseEventHandlerDelivery(policy.Subscriber, result.EventAssertion != nil)
			if result.Delivery != nil && result.Code != "" {
				result.Delivery.Status, result.Delivery.Code = result.Status, result.Code
			}
			if result.EventAssertion != nil && result.Status == "passed" && status != "passed" {
				result.Status = "pending"
			}
		}
		if status == "passed" && len(outputs) > 0 {
			return finishReleaseEventHandlerOutputs(ctx, tx, q, check, account, run, results, capture.Captured > api.MaxScenarioCapturedEvents, subscriber)
		}
		if status != "running" {
			return results, status, code, nil
		}
		if !time.Now().Before(check.DeadlineAt.Time) {
			for i := range results {
				if results[i].Status == "pending" || results[i].Status == "running" || results[i].Status == "awaiting_acknowledgment" {
					results[i].Status, results[i].Code = "timed_out", "fixture_timed_out"
					if delivery := results[i].Delivery; delivery != nil {
						delivery.Status, delivery.Code = results[i].Status, results[i].Code
					}
				}
			}
			return results, "timed_out", "check_deadline_elapsed", nil
		}
		return results, status, code, nil
	}
	if !time.Now().Before(check.DeadlineAt.Time) {
		return results, "timed_out", "sandbox_readiness_timeout", nil
	}
	if sandbox.Status == "live" && (subscriber == nil || subscriber.Status == "live") {
		if err := enqueueReleaseEventHandlerFixtures(ctx, tx, q, check, account, policy); err != nil {
			return nil, "", "", err
		}
	}
	return results, "running", "", nil
}

func pendingReleaseEventHandlerOutput(want *api.ReleaseEventHandlerExpectedEvent) *api.ReleaseEventHandlerEventEvidence {
	if want == nil {
		return nil
	}
	return &api.ReleaseEventHandlerEventEvidence{Source: want.Source, Type: want.Type, Status: "pending"}
}

func finishReleaseEventHandlerOutputs(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, check sqlc.ReleaseEventHandlerCheck, account, run string, results []api.ReleaseEventHandlerResult, overflow bool, subscriber *sqlc.ReadReleaseEventHandlerSubscriberRow) ([]api.ReleaseEventHandlerResult, string, string, error) {
	rows, err := q.ReadReleaseEventHandlerOutputAssertions(ctx, tx, sqlc.ReadReleaseEventHandlerOutputAssertionsParams{
		DeploymentID: check.DeploymentID, Overflow: overflow,
	})
	if err != nil {
		return nil, "", "", err
	}
	observed := make(map[string]sqlc.ReadReleaseEventHandlerOutputAssertionsRow, len(rows))
	for _, row := range rows {
		observed[row.Name] = row
	}
	status, code := "passed", ""
	for i := range results {
		result := &results[i]
		if result.EventAssertion == nil {
			continue
		}
		result.EventAssertion.Status = "passed"
		row, ok := observed[result.Name]
		result.EventAssertion.AcceptedCount = int(row.AcceptedCount)
		if !ok {
			row.Code = "event_evidence_incomplete"
		}
		if row.Code != "" {
			result.EventAssertion.Status, result.Status, result.Code = "failed", "failed", row.Code
			if result.Delivery != nil {
				result.Delivery.Status, result.Delivery.Code = "failed", row.Code
			}
			if status == "passed" {
				status, code = "failed", row.Code
			}
		}
	}
	members := int64(1)
	if subscriber != nil {
		members++
		if status == "passed" {
			status, code, err = observeReleaseEventHandlerHops(ctx, tx, q, check, *subscriber, account, results)
			if err != nil || status == "running" {
				return results, status, code, err
			}
		}
	}
	// No publish can land between the observed inventory and the verdict.
	sealed, err := q.SealScenarioActionPolicies(ctx, tx, sqlc.SealScenarioActionPoliciesParams{
		AccountID: account, RunID: run, AnchorAppID: uuidString(check.SandboxAppID),
		SealedAt: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true},
	})
	if err != nil {
		return nil, "", "", err
	}
	if sealed != members {
		return nil, "", "", ErrConflict
	}
	return results, status, code, nil
}

func releaseEventHandlerFixtureVerdict(rows []sqlc.ReleaseEventHandlerFixtureProgressRow) ([]api.ReleaseEventHandlerResult, string, string) {
	results := make([]api.ReleaseEventHandlerResult, 0, len(rows))
	status, code := "passed", ""
	for _, row := range rows {
		out := api.ReleaseEventHandlerResult{Name: row.Name, Attempts: int(row.Attempts), Acknowledged: row.Acknowledged, Status: "pending", Code: row.Code}
		switch {
		case row.Code == "fixture_timed_out":
			out.Status = "timed_out"
			if status != "failed" {
				status, code = "timed_out", row.Code
			}
		case row.Code != "":
			out.Status, status, code = "failed", "failed", row.Code
		case row.InvocationState == "completed":
			out.Status = "passed"
		default:
			if row.AwaitingAcknowledgment {
				out.Status = "awaiting_acknowledgment"
			} else if row.InvocationState == "dispatching" {
				out.Status = "running"
			}
			if status == "passed" {
				status = "running"
			}
		}
		results = append(results, out)
	}
	return results, status, code
}

func handlerFixtureEnvelope(f api.ReleaseEventHandlerFixture, id, account string, now time.Time) eventcontract.Envelope {
	return eventcontract.Envelope{SpecVersion: eventcontract.CloudEventsSpecVersion, ID: id, Source: f.Source, Type: f.Type,
		Time: now, DataContentType: eventcontract.JSONDataContentType, Data: json.RawMessage(f.Data), AccountID: account}
}

func enqueueReleaseEventHandlerFixtures(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, check sqlc.ReleaseEventHandlerCheck, account string, policy api.ReleaseEventHandlerCheckPolicy) error {
	now, deadline := time.Now().UTC(), check.DeadlineAt.Time
	lease := min(api.ReleaseEventHandlerCheckAcknowledgmentSeconds, max(1, int(deadline.Sub(now)/time.Second)))
	for i, fixture := range policy.Fixtures {
		id := uuid.NewString()
		payload, err := json.Marshal(handlerFixtureEnvelope(fixture, id, account, now))
		if err != nil {
			return err
		}
		headers, _ := json.Marshal(map[string]string{"x-gregale-event-id": id, "x-gregale-event-type": fixture.Type,
			"x-gregale-event-source": fixture.Source, "x-gregale-event-subscription-id": uuidString(check.SandboxDeploymentID),
			"x-gregale-event-acceptance-id": strconv.Itoa(i + 1), "x-gregale-event-fixture": fixture.Name,
			eventAcknowledgmentSecondsHeader: strconv.Itoa(lease)})
		if _, err := enqueueInvocationRow(ctx, tx, Invocation{ID: id, AppID: uuidString(check.SandboxAppID), AccountID: account,
			Source: InvocationAsyncInvoke, State: InvocationPending, Method: "POST", Path: "/", Payload: payload, Headers: headers,
			DueAt: now, DeadlineAt: &deadline}); err != nil {
			return err
		}
		var expected []byte
		if fixture.ExpectResult != "" {
			expected = []byte(fixture.ExpectResult)
		}
		if err := q.InsertReleaseEventHandlerFixture(ctx, tx, sqlc.InsertReleaseEventHandlerFixtureParams{
			DeploymentID: check.DeploymentID, InvocationID: mustPgUUID(id), Ordinal: int32(i + 1),
			Name: fixture.Name, ExpectedResult: expected, RequireAck: fixture.RequireAck,
		}); err != nil {
			return err
		}
	}
	return nil
}

// ReleaseEventHandlerFixtureAcknowledgment is served only by the contained
// guest gateway. Its caller identity comes from the VM's private connection.
func (s *PgStore) ReleaseEventHandlerFixtureAcknowledgment(ctx context.Context, app, run, slug, invocation, token, action string, result json.RawMessage) (api.EventAcknowledgmentStatus, error) {
	if uuid.Validate(app) != nil || uuid.Validate(invocation) != nil || len(run) != 32 || strings.Contains(run, "-") {
		return api.EventAcknowledgmentStatus{}, ErrNotFound
	}
	q := sqlc.New()
	params := sqlc.AuthorizeReleaseEventHandlerFixtureAcknowledgmentParams{
		AppID: mustPgUUID(app), RunID: run, Slug: slug, InvocationID: mustPgUUID(invocation),
	}
	account, err := q.AuthorizeReleaseEventHandlerFixtureAcknowledgment(ctx, s.pool, params)
	if errors.Is(err, pgx.ErrNoRows) {
		account, err = q.AuthorizeReleaseEventHandlerHopAcknowledgment(ctx, s.pool, sqlc.AuthorizeReleaseEventHandlerHopAcknowledgmentParams(params))
	}
	if err != nil {
		return api.EventAcknowledgmentStatus{}, mapErr(err)
	}
	return s.EventAcknowledgment(ctx, uuidString(account), app, invocation, token, action, result)
}
