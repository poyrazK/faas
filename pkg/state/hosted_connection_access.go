package state

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
)

// HostedConnectionReduction only removes authority. A nil KeepProjects leaves
// the existing project boundary unchanged. An explicitly empty selection is
// rejected: use revoke when the connection shouldn't retain any project.
type HostedConnectionReduction struct {
	KeepProjects []string
	InspectOnly  bool
}

type HostedConnectionAccess struct {
	Scopes   []string
	Projects []string
	Limited  bool
	Changed  bool
}

// HostedConnectionAccessStore is deliberately separate from the broad Store
// interface. Only personal hosted keys are eligible for this initial slice.
type HostedConnectionAccessStore interface {
	ReduceHostedConnectionAccess(context.Context, string, string, HostedConnectionReduction) (HostedConnectionAccess, error)
}

var (
	_ HostedConnectionAccessStore = (*MemStore)(nil)
	_ HostedConnectionAccessStore = (*PgStore)(nil)
)

func normalizeHostedConnectionReduction(req HostedConnectionReduction) (HostedConnectionReduction, error) {
	if req.KeepProjects == nil {
		if !req.InspectOnly {
			return req, ErrConflict
		}
		return req, nil
	}
	if !validKeyProjects(req.KeepProjects) {
		return req, ErrConflict
	}
	req.KeepProjects = slices.Clone(req.KeepProjects)
	for i, id := range req.KeepProjects {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil {
			return req, ErrConflict
		}
		req.KeepProjects[i] = parsed.String()
	}
	slices.Sort(req.KeepProjects)
	if len(slices.Compact(slices.Clone(req.KeepProjects))) != len(req.KeepProjects) {
		return req, ErrConflict
	}
	return req, nil
}

func reducedHostedConnectionAccess(scopes, projects []string, limited bool, req HostedConnectionReduction) (HostedConnectionAccess, error) {
	out := HostedConnectionAccess{Scopes: slices.Clone(scopes), Projects: slices.Clone(projects), Limited: limited}
	if !slices.Contains(scopes, api.ScopeAppsRead) || slices.Contains(scopes, api.ScopeAdmin) {
		return HostedConnectionAccess{}, ErrNotFound
	}
	if req.KeepProjects != nil {
		// Existing immutable grants already proved project ownership. This
		// first slice edits those grants only; it never re-resolves slugs.
		if !limited {
			return HostedConnectionAccess{}, ErrConflict
		}
		for _, id := range req.KeepProjects {
			if !slices.Contains(projects, id) {
				return HostedConnectionAccess{}, ErrConflict
			}
		}
		if len(req.KeepProjects) < len(projects) {
			out.Projects, out.Changed = slices.Clone(req.KeepProjects), true
		}
	}
	if req.InspectOnly && !slices.Equal(scopes, []string{api.ScopeAppsRead}) {
		out.Scopes, out.Changed = []string{api.ScopeAppsRead}, true
	}
	return out, nil
}

// ReduceHostedConnectionAccess serializes changes with revocation and rotation
// using their existing key row lock. Native authorization reads the resulting
// scope and project boundary without changing the credential's identity.
func (s *PgStore) ReduceHostedConnectionAccess(ctx context.Context, accountID, keyID string, req HostedConnectionReduction) (HostedConnectionAccess, error) {
	req, err := normalizeHostedConnectionReduction(req)
	if err != nil {
		return HostedConnectionAccess{}, err
	}
	if uuid.Validate(accountID) != nil || uuid.Validate(keyID) != nil {
		return HostedConnectionAccess{}, ErrNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return HostedConnectionAccess{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // best-effort on early return

	var scopes []string
	err = tx.QueryRow(ctx, `SELECT k.scopes FROM api_keys k
JOIN orgs o ON o.id = k.org_id AND o.personal_org AND o.personal_owner_account_id = k.account_id
WHERE k.id = $1::uuid AND k.account_id = $2::uuid AND k.label = $3
  AND k.status = 'active' AND (k.expires_at IS NULL OR k.expires_at > now())
FOR UPDATE OF k`, keyID, accountID, api.MCPLoginKeyLabel).Scan(&scopes)
	if err != nil {
		return HostedConnectionAccess{}, mapErr(err)
	}
	var raw []pgtype.UUID
	err = tx.QueryRow(ctx, `SELECT project_ids FROM api_key_project_limits WHERE key_id = $1::uuid FOR UPDATE`, keyID).Scan(&raw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return HostedConnectionAccess{}, mapErr(err)
	}
	out, err := reducedHostedConnectionAccess(scopes, pgUUIDStrings(raw), err == nil, req)
	if err != nil {
		return HostedConnectionAccess{}, err
	}
	if out.Changed {
		if !slices.Equal(scopes, out.Scopes) {
			if _, err := tx.Exec(ctx, `UPDATE api_keys SET scopes = $2::text[] WHERE id = $1::uuid`, keyID, out.Scopes); err != nil {
				return HostedConnectionAccess{}, mapErr(err)
			}
		}
		if !slices.Equal(pgUUIDStrings(raw), out.Projects) {
			if _, err := tx.Exec(ctx, `UPDATE api_key_project_limits SET project_ids = $2::uuid[] WHERE key_id = $1::uuid`, keyID, pgUUIDList(out.Projects)); err != nil {
				return HostedConnectionAccess{}, mapErr(err)
			}
		}
		// Transactional notification: observers only invalidate after commit.
		if _, err := tx.Exec(ctx, `SELECT pg_notify($1, json_build_object('kind', 'access_reduced', 'account', $2::text, 'key_id', $3::text)::text)`, db.NotifyKeyChanged, accountID, keyID); err != nil {
			return HostedConnectionAccess{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return HostedConnectionAccess{}, err
	}
	return out, nil
}

func (m *MemStore) ReduceHostedConnectionAccess(_ context.Context, accountID, keyID string, req HostedConnectionReduction) (HostedConnectionAccess, error) {
	req, err := normalizeHostedConnectionReduction(req)
	if err != nil {
		return HostedConnectionAccess{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.keys[keyID]
	org := m.orgs[k.OrgID]
	if !ok || k.AccountID != accountID || k.Label != api.MCPLoginKeyLabel || k.Status != string(APIKeyStatusActive) ||
		!org.Personal || org.PersonalOwnerAccountID == nil || *org.PersonalOwnerAccountID != accountID ||
		(k.ExpiresAt != nil && !k.ExpiresAt.After(time.Now())) {
		return HostedConnectionAccess{}, ErrNotFound
	}
	ids, limited := m.keyProjectLimits[k.ID]
	out, err := reducedHostedConnectionAccess(k.Scopes, ids, limited, req)
	if err != nil {
		return HostedConnectionAccess{}, err
	}
	if out.Changed {
		k.Scopes = slices.Clone(out.Scopes)
		m.keys[keyID], m.keyByHash[hex.EncodeToString(k.Hash)] = k, k
		if out.Limited {
			m.keyProjectLimits[keyID] = slices.Clone(out.Projects)
		}
	}
	return out, nil
}
