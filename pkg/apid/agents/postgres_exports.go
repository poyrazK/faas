// adr: 20261217102300
package agents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (h *Handler) exportPostgres(ctx context.Context, g CallbackToken, inv rapInvocation, c *CallbackCaller, app state.App, args postgresArgs) *api.Problem {
	store := h.artifactStore()
	unavailable := func() *api.Problem {
		return h.answerTool(ctx, g, inv, "PostgreSQL export unavailable for this binding, credential or query.")
	}
	if store == nil || c.Postgres.Query == nil {
		return unavailable()
	}
	binding, err := c.Postgres.binding(ctx, app, args.Database, false)
	if err != nil {
		return unavailable()
	}
	owner, problem := h.artifactOwner(ctx, g)
	if problem != nil {
		return problem
	}
	request := api.ManagedPostgresQueryRequest{SQL: args.SQL, MaxRows: args.MaxRows}
	raw, _ := json.Marshal([]any{"postgres-export-v1", app.ID, args.Database, request})
	digest := sha256.Sum256(raw)
	out, err := store.ExportPostgresArtifact(ctx, agentstore.PostgresExportRequest{
		Owner: owner, IssuedAt: g.IssuedAt, AppID: app.ID, CallID: inv.ID, Digest: digest[:],
	}, func(ctx context.Context, id string) (agentstore.PostgresExportReceipt, error) {
		return h.stagePostgresExport(ctx, c.Postgres, app, binding, request, id)
	})
	var limit *agentstore.LimitError
	switch {
	case err == nil:
		access := state.AgentInboxAccess{Scope: api.ScopeDataRead, AppID: app.ID}
		return h.reportEvidence(privateInboxWithAccess(ctx, g, access), g, inv, out, nil)
	case errors.Is(err, agentstore.ErrArtifactConflict):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Export call ID reused", "Retry the original arguments or start a new call.")
	case errors.Is(err, agentstore.ErrPostgresExportPending):
		return api.ErrCapacity("the export is still running")
	case errors.Is(err, agentstore.ErrPostgresExportGone):
		return api.NewProblem(http.StatusGone, api.CodeNotFound, "Export artifact unavailable", "The export expired or was deleted.")
	case errors.As(err, &limit):
		return h.answerTool(ctx, g, inv, limit.Error())
	case errors.Is(err, state.ErrNotFound), errors.Is(err, agentstore.ErrNotFound):
		return unavailable()
	default:
		return api.ErrCapacity("could not store the PostgreSQL export")
	}
}

func (h *Handler) stagePostgresExport(ctx context.Context, a *PostgresAccess, app state.App, binding PostgresBinding,
	request api.ManagedPostgresQueryRequest, id string) (agentstore.PostgresExportReceipt, error) {
	result, err := a.Query(ctx, binding.ID, request)
	if err != nil || result.DatabaseID != binding.ID {
		return agentstore.PostgresExportReceipt{}, state.ErrNotFound
	}
	data, err := postgresExportCSV(result, request.MaxRows)
	if err != nil {
		return agentstore.PostgresExportReceipt{}, err
	}
	if fresh, err := a.binding(ctx, app, binding.ID, false); err != nil || fresh != binding {
		return agentstore.PostgresExportReceipt{}, state.ErrNotFound
	}
	if err := h.Files.Put(ctx, agentartifacts.Key(app.AccountID, id), bytes.NewReader(data)); err != nil {
		return agentstore.PostgresExportReceipt{}, err
	}
	return agentstore.PostgresExportReceipt{
		AgentArtifactReceipt: api.AgentArtifactReceipt{Bytes: int64(len(data)), SHA256: agentartifacts.Digest(data)},
		RowCount:             result.RowCount, Truncated: result.Truncated,
	}, nil
}

type postgresCSVBuffer struct{ data bytes.Buffer }

func (b *postgresCSVBuffer) Write(p []byte) (int, error) {
	if len(p) > api.AgentArtifactMaxBytes-b.data.Len() {
		return 0, state.ErrNotFound
	}
	return b.data.Write(p)
}

func postgresExportCSV(result api.ManagedPostgresQueryResponse, maxRows int) ([]byte, error) {
	if len(result.Columns) == 0 || len(result.Rows) > maxRows || result.RowCount != len(result.Rows) {
		return nil, state.ErrNotFound
	}
	var output postgresCSVBuffer
	writer := csv.NewWriter(&output)
	record := make([]string, len(result.Columns))
	for i, col := range result.Columns {
		record[i] = col.Name
	}
	if err := writer.Write(record); err != nil {
		return nil, err
	}
	for _, row := range result.Rows {
		if len(row) != len(record) {
			return nil, state.ErrNotFound
		}
		for i, value := range row {
			record[i] = ""
			if value != nil {
				record[i] = *value
			}
		}
		if err := writer.Write(record); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return output.data.Bytes(), nil
}
