package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/whycopy"
)

// A failed deployment's hint, why and fix are what the API, the dashboard,
// the failure email, webhooks and MCP show. Writers that passed only a code
// left them empty although the catalog explains it: on production every
// deployment_smoke_failed and deploy_failed row said nothing about what to do
// (2026-12-22). The stores fill them, so a new writer cannot forget to.

// explainDeploymentFailureTx returns the prose to store with a failure,
// naming the deployment's app where the copy has a placeholder for it.
func explainDeploymentFailureTx(ctx context.Context, tx pgx.Tx, id, code, message, hint, why, fix string) (string, string, string, error) {
	var slug string
	err := tx.QueryRow(ctx, `select a.slug from deployments d join apps a on a.id = d.app_id where d.id = $1`, id).Scan(&slug)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", fmt.Errorf("explain deployment failure: read app: %w", err)
	}
	hint, why, fix = whycopy.Explain(code, message, hint, why, fix, whycopy.Values{App: slug, Deployment: id})
	return hint, why, fix, nil
}

func (m *MemStore) explainDeploymentFailureLocked(d *Deployment, code, message, hint, why, fix string) {
	d.ErrorHint, d.ErrorWhy, d.ErrorFix = whycopy.Explain(code, message, hint, why, fix,
		whycopy.Values{App: m.apps[d.AppID].Slug, Deployment: d.ID})
	d.ErrorRelevantLogs = nil
}
