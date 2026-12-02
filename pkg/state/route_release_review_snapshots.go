package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) GetRouteReleaseReviewSnapshot(ctx context.Context, accountID, appID, digest string) (api.RouteReleaseReviewSnapshot, error) {
	row, err := sqlc.New().ReadRouteReleaseReviewSnapshot(ctx, s.pool, sqlc.ReadRouteReleaseReviewSnapshotParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), EvidenceSha256: digest,
	})
	if err != nil {
		return api.RouteReleaseReviewSnapshot{}, mapErr(err)
	}
	return decodeRouteReviewSnapshot(row.EvidenceSha256, row.SavedAt.Time, row.Evidence)
}

func (s *PgStore) SaveRouteReleaseReviewSnapshot(ctx context.Context, accountID, digest string, evidence api.RouteReleaseReviewEvidence) (api.RouteReleaseReviewSnapshot, error) {
	data, err := json.Marshal(evidence)
	if err != nil {
		return api.RouteReleaseReviewSnapshot{}, err
	}
	if err := sqlc.New().InsertRouteReleaseReviewSnapshot(ctx, s.pool, sqlc.InsertRouteReleaseReviewSnapshotParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(evidence.AppID),
		CandidateDeploymentID: mustPgUUID(evidence.CandidateDeployment), Scope: evidence.Scope,
		EnvironmentID: nullablePgUUID(evidence.EnvironmentID), EvidenceSha256: digest, Evidence: data,
	}); err != nil {
		return api.RouteReleaseReviewSnapshot{}, mapErr(err)
	}
	// A concurrent identical save can win the insert and retain its timestamp.
	return s.GetRouteReleaseReviewSnapshot(ctx, accountID, evidence.AppID, digest)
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
