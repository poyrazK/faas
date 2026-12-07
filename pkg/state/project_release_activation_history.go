package state

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type DeploymentProjectActivationHistoryStore interface {
	ListDeploymentProjectActivations(ctx context.Context, accountID, appID, deploymentID string, before cursor.Key, limit int) ([]api.ReleaseDiffActivationItem, error)
}

func (s *PgStore) ListDeploymentProjectActivations(ctx context.Context, accountID, appID, deploymentID string, before cursor.Key, limit int) ([]api.ReleaseDiffActivationItem, error) {
	if limit < 1 || limit > api.ReleaseDiffActivationPageMax+1 {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().ListDeploymentProjectActivations(ctx, s.pool, sqlc.ListDeploymentProjectActivationsParams{
		AccountID: mustPgUUID(accountID), AppID: mustPgUUID(appID), DeploymentID: mustPgUUID(deploymentID),
		BeforeAt: pgtype.Timestamptz{Time: before.CreatedAt, Valid: !before.IsZero()},
		BeforeID: mustPgUUID(before.ID), PageLimit: int32(limit),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	items := make([]api.ReleaseDiffActivationItem, 0, len(rows))
	for _, row := range rows {
		activation := api.ReleaseDiffProjectActivation{
			ID: uuidString(row.ActivationID), ReleaseID: uuidString(row.ReleaseID), Environment: row.Environment,
			PreviousReleaseID: uuidString(row.PreviousReleaseID), PreviousDeploymentID: uuidString(row.PreviousDeploymentID),
			PreviousActivationID: uuidString(row.PreviousActivationID),
		}
		var servingBefore []api.ReleaseDiffServingRelease
		if err := json.Unmarshal(row.ServingBefore, &servingBefore); err != nil {
			return nil, fmt.Errorf("state: decode project activation fallback for history: %w", err)
		}
		items = append(items, activationHistoryItem(activation, row.RecordedAt.Time, servingBefore,
			row.BaselineAvailable, row.BaselineRetained, int(row.BaselineRevision), row.Reactivation))
	}
	return items, nil
}

func (m *MemStore) ListDeploymentProjectActivations(_ context.Context, accountID, appID, deploymentID string, before cursor.Key, limit int) ([]api.ReleaseDiffActivationItem, error) {
	if limit < 1 || limit > api.ReleaseDiffActivationPageMax+1 {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	app := m.apps[appID]
	if deployment, ok := m.deployments[deploymentID]; !ok || deployment.AppID != appID || app.AccountID != accountID || app.ProjectID == "" {
		return []api.ReleaseDiffActivationItem{}, nil
	}
	receipts := make([]deploymentReleaseReceipt, 0, len(m.projectReleaseActivations[deploymentID]))
	for _, receipt := range m.projectReleaseActivations[deploymentID] {
		if receipt.flagScope.ProjectID == app.ProjectID && receipt.flagScope.AccountID == accountID {
			receipts = append(receipts, receipt)
		}
	}
	slices.SortFunc(receipts, func(a, b deploymentReleaseReceipt) int {
		if cmp := b.recordedAt.Compare(a.recordedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(b.baseline.ProjectActivation.ID, a.baseline.ProjectActivation.ID)
	})
	items := make([]api.ReleaseDiffActivationItem, 0, min(limit, len(receipts)))
	weighted := m.deploymentFirstTraffic[deploymentID].recordedAt
	for i, receipt := range receipts {
		activation := *receipt.baseline.ProjectActivation
		if !before.IsZero() && (receipt.recordedAt.After(before.CreatedAt) ||
			(receipt.recordedAt.Equal(before.CreatedAt) && activation.ID >= before.ID)) {
			continue
		}
		priorID := receipt.baseline.PriorDeploymentID()
		prior := m.deployments[priorID]
		if prior.AppID != appID {
			prior = Deployment{}
		}
		available := prior.AppID == appID && prior.DeletedAt == nil
		snapshot := receipt.baselineSnapshot
		retained := snapshot != nil && snapshot.Version == 1 && snapshot.DeploymentID == priorID
		revision := prior.Revision
		if revision == 0 && retained {
			revision = snapshot.Revision
		}
		reactivation := i+1 < len(receipts) || activation.PreviousReleaseID != "" && !weighted.IsZero() && weighted.Before(receipt.recordedAt)
		items = append(items, activationHistoryItem(activation, receipt.recordedAt, slices.Clone(receipt.baseline.ServingBefore),
			available, retained, revision, reactivation))
		if len(items) == limit {
			break
		}
	}
	return items, nil
}

func activationHistoryItem(activation api.ReleaseDiffProjectActivation, recordedAt time.Time, servingBefore []api.ReleaseDiffServingRelease,
	baselineAvailable, baselineRetained bool, baselineRevision int, reactivation bool) api.ReleaseDiffActivationItem {
	item := api.ReleaseDiffActivationItem{
		Activation: activation, RecordedAt: recordedAt.UTC(), ServingBefore: servingBefore,
		BaselineStatus: api.ReleaseDiffActivationBaselineAbsent, Reactivation: reactivation,
	}
	if id := activation.PreviousDeploymentID; id != "" {
		item.Baseline = &api.ReleaseDiffActivationSide{DeploymentID: id, Revision: baselineRevision}
	} else {
		switch len(servingBefore) {
		case 1:
			item.Baseline = &api.ReleaseDiffActivationSide{DeploymentID: servingBefore[0].DeploymentID, Revision: servingBefore[0].Revision}
		case 0:
		default:
			item.BaselineStatus = api.ReleaseDiffActivationBaselineSplit
		}
	}
	if item.Baseline != nil {
		item.BaselineStatus = api.ReleaseDiffActivationBaselineUnavailable
		if baselineAvailable {
			item.BaselineStatus = api.ReleaseDiffActivationBaselineAvailable
		} else {
			item.BaselineRetained = baselineRetained
		}
	}
	return item
}
