package agents

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var ErrSandboxJobDefinitionLimit = errors.New("sandbox job definition limit reached")
var ErrSandboxJobDefinitionConflict = errors.New("sandbox job definition has changed")

// ErrSandboxJobDefinitionInUse refuses to delete a definition that an
// unfinished job runs, a stored workflow names or a pull request trigger uses.
var ErrSandboxJobDefinitionInUse = errors.New("sandbox job definition is in use")

// Keep the existing flat JSONB shape (including workflow paths) readable by
// older workers. Only the store can write the extra provenance field.
type storedJobDefinition struct {
	api.CreateSandboxJobRequest
	RestoredFromRevision int `json:"_restored_from_revision,omitempty"`
}

func definitionFrom(row sqlc.GetSandboxJobDefinitionRow, err error) (api.SandboxJobDefinition, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return api.SandboxJobDefinition{}, ErrNotFound
	}
	if err != nil {
		return api.SandboxJobDefinition{}, err
	}
	out := api.SandboxJobDefinition{SandboxJobDefinitionRef: api.SandboxJobDefinitionRef{Name: row.Name, Revision: int(row.Revision)}, CreatedAt: row.CreatedAt.Time}
	out.Draft = row.Draft
	out.LatestRevision = int(row.LatestRevision)
	out.PreviousActiveRevision = int(row.PreviousActiveRevision)
	var stored storedJobDefinition
	err = json.Unmarshal(row.Spec, &stored)
	out.Spec, out.RestoredFromRevision = stored.CreateSandboxJobRequest, stored.RestoredFromRevision
	return out, err
}

func (s *Store) SandboxJobDefinition(ctx context.Context, account, name string, revision int) (api.SandboxJobDefinition, error) {
	if prob := api.ValidateSandboxJobDefinitionRef(name, revision); prob != nil {
		return api.SandboxJobDefinition{}, prob
	}
	return definitionFrom(s.q.GetSandboxJobDefinition(ctx, s.pool, sqlc.GetSandboxJobDefinitionParams{AccountID: account, Name: name, Revision: int32(revision)}))
}

func (s *Store) ListSandboxJobDefinitions(ctx context.Context, account string) (api.SandboxJobDefinitionList, error) {
	rows, err := s.q.ListSandboxJobDefinitions(ctx, s.pool, account)
	if err != nil {
		return api.SandboxJobDefinitionList{}, err
	}
	out := api.SandboxJobDefinitionList{Items: make([]api.SandboxJobDefinitionRef, 0, len(rows))}
	for _, row := range rows {
		ref := api.SandboxJobDefinitionRef{Name: row.Name, Revision: int(row.Revision)}
		if row.Draft {
			out.Drafts = append(out.Drafts, ref)
		} else {
			out.Items = append(out.Items, ref)
		}
	}
	return out, nil
}

// Writers serialize on the same account lock used for job admission. Versions
// are append-only. Repeating the current spec returns its original revision.
func (s *Store) PutSandboxJobDefinition(ctx context.Context, account, name string, spec api.CreateSandboxJobRequest) (api.SandboxJobDefinition, error) {
	return s.saveJobDefinition(ctx, account, name, spec, false)
}

func (s *Store) PutSandboxJobDefinitionDraft(ctx context.Context, account, name string, spec api.CreateSandboxJobRequest) (api.SandboxJobDefinition, error) {
	return s.saveJobDefinition(ctx, account, name, spec, true)
}

func (s *Store) saveJobDefinition(ctx context.Context, account, name string, spec api.CreateSandboxJobRequest, draft bool) (api.SandboxJobDefinition, error) {
	var out api.SandboxJobDefinition
	if prob := api.ValidateSandboxJobDefinitionRef(name, 0); prob != nil {
		return out, prob
	}
	if prob := spec.ValidateDefinition(); prob != nil {
		return out, prob
	}
	encoded, err := json.Marshal(spec)
	if err != nil {
		return out, err
	}
	// Normalize optional empty lists in the same way as persisted requests.
	var canonical api.CreateSandboxJobRequest
	if err := json.Unmarshal(encoded, &canonical); err != nil {
		return out, err
	}
	err = s.locked(ctx, account, func(tx pgx.Tx) error {
		params := sqlc.GetSandboxJobDefinitionParams{AccountID: account, Name: name}
		active, err := definitionFrom(s.q.GetSandboxJobDefinition(ctx, tx, params))
		switch {
		case errors.Is(err, ErrNotFound) && draft:
			return err
		case errors.Is(err, ErrNotFound):
			count, err := s.q.CountSandboxJobDefinitionNames(ctx, tx, account)
			if err != nil {
				return err
			}
			if count >= api.SandboxJobDefinitionNamesMax {
				return ErrSandboxJobDefinitionLimit
			}
		case err != nil:
			return err
		case !draft && active.Spec.SamePlan(canonical):
			out = active
			return nil
		case !draft:
			protection, err := s.jobProtection(ctx, tx, account, name)
			if err != nil {
				return err
			}
			if protection.Policy.RequireDraft {
				return ErrSandboxJobDefinitionProtected
			}
		case draft && active.LatestRevision > active.Revision:
			params.Revision = int32(active.LatestRevision)
			last, err := definitionFrom(s.q.GetSandboxJobDefinition(ctx, tx, params))
			if err != nil {
				return err
			}
			if last.Spec.SamePlan(canonical) {
				out = last
				return nil
			}
		}
		out, err = s.appendJobDefinition(ctx, tx, account, name, active.LatestRevision+1, encoded, draft, "")
		if err != nil || draft {
			return err
		}
		// Changed saves are only possible without protection. Repeated
		// saves and staging return before this publication is recorded.
		return s.recordJobPublication(ctx, tx, account, out.SandboxJobDefinitionRef, api.SandboxJobPublicationSave, api.SandboxJobDefinitionProtection{}, nil)
	})
	if err != nil {
		return api.SandboxJobDefinition{}, err
	}
	return out, nil
}

func (s *Store) appendJobDefinition(ctx context.Context, tx pgx.Tx, account, name string, revision int, encoded []byte, draft bool, version string) (api.SandboxJobDefinition, error) {
	if revision > api.SandboxJobDefinitionRevisionsMax {
		return api.SandboxJobDefinition{}, ErrSandboxJobDefinitionLimit
	}
	var err error
	if draft {
		err = s.q.AddSandboxJobDefinitionDraft(ctx, tx, sqlc.AddSandboxJobDefinitionDraftParams{AccountID: account, Name: name, Revision: int32(revision), Spec: encoded})
	} else {
		err = s.q.AddSandboxJobDefinition(ctx, tx, sqlc.AddSandboxJobDefinitionParams{AccountID: account, Name: name, Revision: int32(revision), Spec: encoded, ProtectionVersion: version})
	}
	if err != nil {
		return api.SandboxJobDefinition{}, err
	}
	return definitionFrom(s.q.GetSandboxJobDefinition(ctx, tx, sqlc.GetSandboxJobDefinitionParams{AccountID: account, Name: name, Revision: int32(revision)}))
}

// ActivateSandboxJobDefinition moves an immutable draft into published
// history. The caller has checked the plan and any requested gate against
// these exact revisions. Neither revision can be reused by another writer.
func (s *Store) ActivateSandboxJobDefinition(ctx context.Context, account, name string, revision, expected int) (api.SandboxJobDefinition, error) {
	return s.ActivateCheckedSandboxJobDefinition(ctx, account, name, revision, expected, "", nil)
}

func (s *Store) ActivateCheckedSandboxJobDefinition(ctx context.Context, account, name string, revision, expected int, version string, gate *api.SandboxJobDefinitionGateResult) (api.SandboxJobDefinition, error) {
	var out api.SandboxJobDefinition
	if prob := (api.SandboxJobDefinitionPromotion{Revision: revision, ExpectedActiveRevision: expected}).Validate(name); prob != nil {
		return out, prob
	}
	err := s.locked(ctx, account, func(tx pgx.Tx) error {
		params := sqlc.GetSandboxJobDefinitionParams{AccountID: account, Name: name}
		active, err := definitionFrom(s.q.GetSandboxJobDefinition(ctx, tx, params))
		if err != nil {
			return err
		}
		if active.Revision != expected {
			return ErrSandboxJobDefinitionConflict
		}
		protection, err := s.jobProtection(ctx, tx, account, name)
		if err != nil {
			return err
		}
		if protection.Version != version {
			return ErrSandboxJobDefinitionConflict
		}
		if !protection.permits(name, revision, expected, gate) {
			return ErrSandboxJobDefinitionProtected
		}
		n, err := s.q.PromoteSandboxJobDefinition(ctx, tx, sqlc.PromoteSandboxJobDefinitionParams{AccountID: account, Name: name, Revision: int32(revision), ProtectionVersion: version})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrNotFound
		}
		out, err = definitionFrom(s.q.GetSandboxJobDefinition(ctx, tx, params))
		if err != nil {
			return err
		}
		if prob := out.Spec.ValidateDefinition(); prob != nil {
			return prob
		}
		return s.recordJobPublication(ctx, tx, account, out.SandboxJobDefinitionRef, api.SandboxJobPublicationPromotion, protection.Policy, gate)
	})
	if err != nil {
		return api.SandboxJobDefinition{}, err
	}
	return out, nil
}

// RollbackSandboxJobDefinition serializes with ordinary saves. An explicit
// rollback always creates a receipt, even when two stored plans are equal.
func (s *Store) RollbackSandboxJobDefinition(ctx context.Context, account, name string, req api.SandboxJobDefinitionRollback) (api.SandboxJobDefinition, error) {
	var out api.SandboxJobDefinition
	if prob := req.Validate(name); prob != nil {
		return out, prob
	}
	err := s.locked(ctx, account, func(tx pgx.Tx) error {
		params := sqlc.GetSandboxJobDefinitionParams{AccountID: account, Name: name}
		latest, err := definitionFrom(s.q.GetSandboxJobDefinition(ctx, tx, params))
		if err != nil {
			return err
		}
		if latest.Revision != req.ExpectedCurrentRevision {
			return ErrSandboxJobDefinitionConflict
		}
		if latest.LatestRevision >= api.SandboxJobDefinitionRevisionsMax {
			return ErrSandboxJobDefinitionLimit
		}
		params.Revision = int32(req.Revision)
		source, err := definitionFrom(s.q.GetSandboxJobDefinition(ctx, tx, params))
		if err != nil {
			return err
		}
		if source.Draft {
			return ErrSandboxJobDefinitionConflict
		}
		if prob := source.Spec.ValidateDefinition(); prob != nil {
			return prob
		}
		encoded, err := json.Marshal(storedJobDefinition{CreateSandboxJobRequest: source.Spec, RestoredFromRevision: source.Revision})
		if err != nil {
			return err
		}
		// Only this explicit operation can publish a previously active
		// plan without evaluating the gate. Protection stays in force.
		protection, err := s.jobProtection(ctx, tx, account, name)
		if err != nil {
			return err
		}
		out, err = s.appendJobDefinition(ctx, tx, account, name, latest.LatestRevision+1, encoded, false, protection.Version)
		if err != nil {
			return err
		}
		return s.recordJobPublication(ctx, tx, account, out.SandboxJobDefinitionRef, api.SandboxJobPublicationRollback, protection.Policy, nil)
	})
	if err != nil {
		return api.SandboxJobDefinition{}, err
	}
	return out, nil
}

// DeleteSandboxJobDefinition removes every revision, draft and publication of
// an unprotected definition that no unfinished job, stored workflow or pull
// request trigger uses, which frees its name. Finished jobs keep their own copy of the plan they ran.
func (s *Store) DeleteSandboxJobDefinition(ctx context.Context, account, name string) error {
	return s.locked(ctx, account, func(tx pgx.Tx) error {
		protection, err := s.jobProtection(ctx, tx, account, name)
		if err != nil {
			return err
		}
		if protection.Version != "" {
			return ErrSandboxJobDefinitionProtected
		}
		params := sqlc.SandboxJobDefinitionInUseParams{AccountID: account, Name: name}
		inUse, err := s.q.SandboxJobDefinitionInUse(ctx, tx, params)
		if err != nil {
			return err
		}
		if inUse {
			return ErrSandboxJobDefinitionInUse
		}
		n, err := s.q.DeleteSandboxJobDefinition(ctx, tx, sqlc.DeleteSandboxJobDefinitionParams{AccountID: account, Name: name})
		if err == nil && n == 0 {
			err = ErrNotFound
		}
		return err
	})
}
