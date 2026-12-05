package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) GetRouteReleaseVerdictSnapshot(ctx context.Context, accountID, appID, digest string) (api.RouteReleaseVerdictSnapshot, error) {
	return getRouteReleaseVerdictSnapshot(ctx, s.pool, accountID, appID, digest)
}

func getRouteReleaseVerdictSnapshot(ctx context.Context, db sqlc.DBTX, accountID, appID, digest string) (api.RouteReleaseVerdictSnapshot, error) {
	row, err := sqlc.New().ReadRouteReleaseVerdictSnapshot(ctx, db, sqlc.ReadRouteReleaseVerdictSnapshotParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), EvidenceSha256: digest,
	})
	if err != nil {
		return api.RouteReleaseVerdictSnapshot{}, mapErr(err)
	}
	return decodeRouteVerdictSnapshot(row.EvidenceSha256, row.SavedAt.Time, row.Evidence)
}

func (s *PgStore) SaveRouteReleaseVerdictSnapshot(ctx context.Context, accountID, digest string, evidence api.RouteReleaseVerdictEvidence, requireCurrent bool, measurements RouteReleaseMeasurements) (api.RouteReleaseVerdictSnapshot, error) {
	data, err := json.Marshal(evidence)
	if err != nil {
		return api.RouteReleaseVerdictSnapshot{}, err
	}
	proof, err := json.Marshal(measurements)
	if err != nil {
		return api.RouteReleaseVerdictSnapshot{}, err
	}
	return saveRouteReleaseSnapshotWithBudget(ctx, s, accountID, evidence.AppID, evidence.Scope, evidence.EnvironmentID, evidence.Comparison.Verdict, requireCurrent,
		func(db sqlc.DBTX) (api.RouteReleaseVerdictSnapshot, error) {
			// The comparison's baseline reports app coverage even when the
			// route has no budget. Its route-specific gaps are separate.
			var gaps []string
			for _, gap := range evidence.Comparison.Baseline.TelemetryGaps {
				switch gap {
				case "telemetry_coverage_unknown", "telemetry_window_incomplete", "telemetry_ingestion_pending":
					gaps = append(gaps, gap)
				}
			}
			matches, err := sqlc.New().InsertRouteReleaseVerdictSnapshot(ctx, db, sqlc.InsertRouteReleaseVerdictSnapshotParams{
				AccountID: mustPgUUID(accountID), AppID: mustPgUUID(evidence.AppID),
				BaselineDeploymentID:  mustPgUUID(evidence.Comparison.BaselineDeployment),
				CandidateDeploymentID: mustPgUUID(evidence.Comparison.CandidateDeployment),
				Scope:                 evidence.Scope, EnvironmentID: nullablePgUUID(evidence.EnvironmentID), EvidenceSha256: digest, Evidence: data,
				RequireCurrent: requireCurrent, ExpectedGaps: gaps, ExpectedMeasurements: proof, WindowFrom: NewPgtypeTime(evidence.From),
				AdmissionUntil: NewPgtypeTime(evidence.Until), CompletionUntil: NewPgtypeTime(evidence.Until.Add(api.CustomerRequestEnvelopeTimeout)),
			})
			if err != nil {
				return api.RouteReleaseVerdictSnapshot{}, mapErr(err)
			}
			if requireCurrent && !matches.CandidateEligible {
				return api.RouteReleaseVerdictSnapshot{}, ErrNotFound
			}
			if !matches.CoverageMatches {
				return api.RouteReleaseVerdictSnapshot{}, ErrRouteReleaseCoverageChanged
			}
			if !matches.MeasurementsMatch {
				return api.RouteReleaseVerdictSnapshot{}, ErrRouteReleaseMeasurementsChanged
			}
			// A concurrent identical save can win the insert and retain its timestamp.
			return getRouteReleaseVerdictSnapshot(ctx, db, accountID, evidence.AppID, digest)
		})
}

func (s *PgStore) ListRouteReleaseVerdictSnapshots(ctx context.Context, accountID, appID, candidateID, before string, limit int32) ([]api.RouteReleaseVerdictSnapshot, error) {
	rows, err := sqlc.New().ListRouteReleaseVerdictSnapshots(ctx, s.pool, sqlc.ListRouteReleaseVerdictSnapshotsParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID),
		CandidateDeploymentID: mustPgUUID(candidateID), BeforeDigest: before, RowLimit: limit,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]api.RouteReleaseVerdictSnapshot, 0, len(rows))
	for _, row := range rows {
		snapshot, err := decodeRouteVerdictSnapshot(row.EvidenceSha256, row.SavedAt.Time, row.Evidence)
		if err != nil {
			return nil, err
		}
		out = append(out, snapshot)
	}
	return out, nil
}

func decodeRouteVerdictSnapshot(digest string, savedAt time.Time, raw []byte) (api.RouteReleaseVerdictSnapshot, error) {
	out := api.RouteReleaseVerdictSnapshot{EvidenceSHA256: digest, SavedAt: savedAt.UTC()}
	err := json.Unmarshal(raw, &out.Evidence)
	return out, err
}
