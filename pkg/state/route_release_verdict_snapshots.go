package state

import (
	"context"
	"encoding/json"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *PgStore) GetRouteReleaseVerdictSnapshot(ctx context.Context, accountID, appID, digest string) (api.RouteReleaseVerdictSnapshot, error) {
	row, err := sqlc.New().ReadRouteReleaseVerdictSnapshot(ctx, s.pool, sqlc.ReadRouteReleaseVerdictSnapshotParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), EvidenceSha256: digest,
	})
	if err != nil {
		return api.RouteReleaseVerdictSnapshot{}, mapErr(err)
	}
	return decodeRouteVerdictSnapshot(row.EvidenceSha256, row.SavedAt.Time, row.Evidence)
}

func (s *PgStore) SaveRouteReleaseVerdictSnapshot(ctx context.Context, accountID, digest string, evidence api.RouteReleaseVerdictEvidence) (api.RouteReleaseVerdictSnapshot, error) {
	data, err := json.Marshal(evidence)
	if err != nil {
		return api.RouteReleaseVerdictSnapshot{}, err
	}
	if err := sqlc.New().InsertRouteReleaseVerdictSnapshot(ctx, s.pool, sqlc.InsertRouteReleaseVerdictSnapshotParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(evidence.AppID),
		CandidateDeploymentID: mustPgUUID(evidence.Comparison.CandidateDeployment),
		EvidenceSha256:        digest, Evidence: data,
	}); err != nil {
		return api.RouteReleaseVerdictSnapshot{}, mapErr(err)
	}
	// Read after the insert, so a concurrent identical save returns the
	// original evidence and timestamp.
	return s.GetRouteReleaseVerdictSnapshot(ctx, accountID, evidence.AppID, digest)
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
