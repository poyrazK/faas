package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ErrRouteReleaseCoverageChanged means the telemetry proof no longer matches the review.
var ErrRouteReleaseCoverageChanged = errors.New("route release telemetry coverage changed")

// ErrRouteReleaseMeasurementsChanged means the measured samples changed before the save.
var ErrRouteReleaseMeasurementsChanged = errors.New("route release measurements changed")

// RouteReleaseMeasurements carries database fingerprints from the queries that
// produced the evidence. A nil field means that query was not needed.
type RouteReleaseMeasurements struct {
	Overlap *RouteReleaseOverlapMeasurement `json:"overlap,omitempty"`
	Traffic *RouteReleaseTrafficMeasurement `json:"traffic,omitempty"`
}

type RouteReleaseOverlapMeasurement struct {
	Methods     []string `json:"methods"`
	Paths       []string `json:"paths"`
	Fingerprint string   `json:"fingerprint"`
}

type RouteReleaseTrafficMeasurement struct {
	Method    string `json:"method"`
	Path      string `json:"path"`
	Baseline  string `json:"baseline"`
	Candidate string `json:"candidate"`
}

func (s *PgStore) GetRouteReleaseReviewSnapshot(ctx context.Context, accountID, appID, digest string) (api.RouteReleaseReviewSnapshot, error) {
	return getRouteReleaseReviewSnapshot(ctx, s.pool, accountID, appID, digest)
}

func getRouteReleaseReviewSnapshot(ctx context.Context, db sqlc.DBTX, accountID, appID, digest string) (api.RouteReleaseReviewSnapshot, error) {
	row, err := sqlc.New().ReadRouteReleaseReviewSnapshot(ctx, db, sqlc.ReadRouteReleaseReviewSnapshotParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), EvidenceSha256: digest,
	})
	if err != nil {
		return api.RouteReleaseReviewSnapshot{}, mapErr(err)
	}
	return decodeRouteReviewSnapshot(row.EvidenceSha256, row.SavedAt.Time, row.Evidence)
}

func (s *PgStore) SaveRouteReleaseReviewSnapshot(ctx context.Context, accountID, digest string, evidence api.RouteReleaseReviewEvidence, requireCurrent bool, measurements RouteReleaseMeasurements) (api.RouteReleaseReviewSnapshot, error) {
	data, err := json.Marshal(evidence)
	if err != nil {
		return api.RouteReleaseReviewSnapshot{}, err
	}
	proof, err := json.Marshal(measurements)
	if err != nil {
		return api.RouteReleaseReviewSnapshot{}, err
	}
	var verdict *api.RouteReleaseVerdict
	if len(evidence.Routes) > 0 {
		// Every row in a review uses the same effective budget.
		verdict = &evidence.Routes[0].Verdict
	}
	return saveRouteReleaseSnapshotWithBudget(ctx, s, accountID, evidence.AppID, evidence.Scope, evidence.EnvironmentID, verdict, requireCurrent,
		func(db sqlc.DBTX) (api.RouteReleaseReviewSnapshot, error) {
			var gaps []string
			if verdict != nil {
				gaps = verdict.TelemetryGaps
			}
			matches, err := sqlc.New().InsertRouteReleaseReviewSnapshot(ctx, db, sqlc.InsertRouteReleaseReviewSnapshotParams{
				AccountID: mustPgUUID(accountID), AppID: mustPgUUID(evidence.AppID),
				BaselineDeploymentID: mustPgUUID(evidence.BaselineDeployment), CandidateDeploymentID: mustPgUUID(evidence.CandidateDeployment), Scope: evidence.Scope,
				EnvironmentID: nullablePgUUID(evidence.EnvironmentID), EvidenceSha256: digest, Evidence: data,
				RequireCurrent: requireCurrent, ExpectedGaps: gaps, ExpectedMeasurements: proof, WindowFrom: NewPgtypeTime(evidence.From),
				AdmissionUntil: NewPgtypeTime(evidence.Until), CompletionUntil: NewPgtypeTime(evidence.Until.Add(api.CustomerRequestEnvelopeTimeout)),
			})
			if err != nil {
				return api.RouteReleaseReviewSnapshot{}, mapErr(err)
			}
			if requireCurrent && !matches.CandidateEligible {
				return api.RouteReleaseReviewSnapshot{}, ErrNotFound
			}
			if !matches.CoverageMatches {
				return api.RouteReleaseReviewSnapshot{}, ErrRouteReleaseCoverageChanged
			}
			if !matches.MeasurementsMatch {
				return api.RouteReleaseReviewSnapshot{}, ErrRouteReleaseMeasurementsChanged
			}
			// A concurrent identical save can win the insert and retain its timestamp.
			return getRouteReleaseReviewSnapshot(ctx, db, accountID, evidence.AppID, digest)
		})
}

func saveRouteReleaseSnapshotWithBudget[T any](ctx context.Context, s *PgStore, accountID, appID, scope, environmentID string,
	verdict *api.RouteReleaseVerdict, requireCurrent bool, save func(sqlc.DBTX) (T, error)) (T, error) {
	if !requireCurrent {
		return save(s.pool)
	}
	var empty T
	if verdict == nil || verdict.BudgetRevision == nil {
		return empty, ErrRouteHealthRevision
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return empty, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := setRouteAnalyticsStatementTimeout(ctx, tx, api.RouteAnalyticsQueryTimeout); err != nil {
		return empty, mapErr(err)
	}
	// Both budget writers take this lock before changing the effective
	// policy. Read it after acquiring the lock and hold it through the save.
	if _, err := sqlc.New().LockRoutePolicyAccount(ctx, tx, sqlc.LockRoutePolicyAccountParams{AccountID: accountID, AppID: appID}); err != nil {
		return empty, routePolicyReadError(err)
	}
	current, err := pgEnvironmentBudgetConfig(ctx, tx, accountID, appID, scope, true)
	if err != nil {
		return empty, err
	}
	if current.EnvironmentID != environmentID || current.BudgetSource != verdict.BudgetSource || current.Config.Revision != *verdict.BudgetRevision {
		return empty, ErrRouteHealthRevision
	}
	snapshot, err := save(tx)
	if err != nil {
		return empty, err
	}
	if err := tx.Commit(ctx); err != nil {
		return empty, err
	}
	return snapshot, nil
}

func (s *PgStore) ListRouteReleaseReviewSnapshots(ctx context.Context, accountID, appID, candidateID, scope, environmentID, before string, limit int32) ([]api.RouteReleaseReviewSnapshot, error) {
	rows, err := sqlc.New().ListRouteReleaseReviewSnapshots(ctx, s.pool, sqlc.ListRouteReleaseReviewSnapshotsParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID),
		CandidateDeploymentID: mustPgUUID(candidateID), Scope: scope,
		EnvironmentID: nullablePgUUID(environmentID), BeforeDigest: before, RowLimit: limit,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]api.RouteReleaseReviewSnapshot, 0, len(rows))
	for _, row := range rows {
		snapshot, err := decodeRouteReviewSnapshot(row.EvidenceSha256, row.SavedAt.Time, row.Evidence)
		if err != nil {
			return nil, err
		}
		out = append(out, snapshot)
	}
	return out, nil
}

func decodeRouteReviewSnapshot(digest string, savedAt time.Time, raw []byte) (api.RouteReleaseReviewSnapshot, error) {
	out := api.RouteReleaseReviewSnapshot{EvidenceSHA256: digest, SavedAt: savedAt.UTC()}
	err := json.Unmarshal(raw, &out.Evidence)
	return out, err
}
