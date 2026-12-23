package agents

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

type sandboxJobPublisherKey struct{}

// WithSandboxJobPublisher carries the authenticated principal across the
// store boundary. A client-supplied job spec cannot set this attribution.
func WithSandboxJobPublisher(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, sandboxJobPublisherKey{}, actor)
}

func (s *Store) recordJobPublication(ctx context.Context, tx pgx.Tx, account string, ref api.SandboxJobDefinitionRef, method string, policy api.SandboxJobDefinitionProtection, gate *api.SandboxJobDefinitionGateResult) error {
	actor, _ := ctx.Value(sandboxJobPublisherKey{}).(string)
	if actor == "" {
		actor = "system"
	}
	protection, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	params := sqlc.RecordSandboxJobPublicationParams{
		AccountID: account, Name: ref.Name, Revision: int32(ref.Revision),
		Method: method, PublishedBy: actor, Protection: protection,
	}
	if gate != nil {
		params.Gate, err = json.Marshal(gate)
		if err != nil {
			return err
		}
	}
	return s.q.RecordSandboxJobPublication(ctx, tx, params)
}

func (s *Store) SandboxJobDefinitionHistory(ctx context.Context, account, name string, opts api.SandboxJobDefinitionHistoryOptions) (api.SandboxJobDefinitionHistory, error) {
	var out api.SandboxJobDefinitionHistory
	if prob := opts.Validate(name); prob != nil {
		return out, prob
	}
	limit := opts.Limit
	if limit == 0 {
		limit = api.SandboxJobPublicationPageSize
	}
	rows, err := s.q.SandboxJobDefinitionHistory(ctx, s.pool, sqlc.SandboxJobDefinitionHistoryParams{
		AccountID: account, Name: name, BeforeRevision: int32(opts.BeforeRevision), MaxRows: int32(limit + 1),
	})
	if err != nil {
		return out, err
	}
	if len(rows) == 0 {
		if opts.BeforeRevision == 0 {
			return out, ErrNotFound
		}
		// A cursor below the first publication yields an empty page only
		// when the name actually exists in this account.
		if _, err := s.SandboxJobDefinition(ctx, account, name, 0); err != nil {
			return out, err
		}
	}
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextBeforeRevision = int(rows[limit-1].Revision)
	}
	out.Name = name
	out.Items = make([]api.SandboxJobDefinitionPublication, 0, len(rows))
	for _, row := range rows {
		item := api.SandboxJobDefinitionPublication{
			Revision: int(row.Revision), PreviousActiveRevision: int(row.PreviousActiveRevision),
			RestoredFromRevision: int(row.RestoredFromRevision), Method: row.Method, PublishedBy: row.PublishedBy,
		}
		if row.PublishedAt.Valid {
			at := row.PublishedAt.Time.UTC()
			item.PublishedAt = &at
			if err := json.Unmarshal(row.Protection, &item.Protection); err != nil {
				return api.SandboxJobDefinitionHistory{}, err
			}
		}
		if len(row.Gate) > 0 {
			if err := json.Unmarshal(row.Gate, &item.Gate); err != nil {
				return api.SandboxJobDefinitionHistory{}, err
			}
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}
