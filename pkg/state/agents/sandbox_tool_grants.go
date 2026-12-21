package agents

// Sandbox tool grants (ADR-20261218142233 §7). An owner grants one tool to
// another account, or to every member of an org, for a version range until
// an expiry. A grantee's calls run in, and are billed to, the owner's
// account, at most CallsPerDay a day per grant.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Grantee kinds.
const (
	SandboxToolGranteeAccount = "account"
	SandboxToolGranteeOrg     = "org"
)

// SandboxToolGrant is one live grant. MaxVersion 0 means every version
// from MinVersion.
type SandboxToolGrant struct {
	ID           string
	ToolID       string
	ToolName     string
	AccountID    string
	GranteeKind  string
	GranteeID    string
	GranteeLabel string
	MinVersion   int
	MaxVersion   int
	CallsPerDay  int
	// PriceMillicents, when set, replaces the version's per-call price for
	// this grantee (USD millicents).
	PriceMillicents *int64
	ExpiresAt       time.Time
	CreatedAt       time.Time
}

// Price is what the grantee pays per succeeded call of a version priced
// versionPrice.
func (g SandboxToolGrant) Price(versionPrice int64) int64 {
	if g.PriceMillicents != nil {
		return *g.PriceMillicents
	}
	return versionPrice
}

// grantPrice reads a grant row's price column, -1 for none.
func grantPrice(v int64) *int64 {
	if v < 0 {
		return nil
	}
	return &v
}

// Covers reports whether the grant lets a call run version n at now.
func (g SandboxToolGrant) Covers(n int, now time.Time) bool {
	return n >= g.MinVersion && (g.MaxVersion == 0 || n <= g.MaxVersion) && now.Before(g.ExpiresAt)
}

// SandboxToolGrantCreate grants the owner's tool ToolID. GrantsMax is the
// plan's SandboxToolGrantsMax. PendingID, on a grant to an account, is the
// pending grantee id of its email: that pending grant is replaced too.
type SandboxToolGrantCreate struct {
	SandboxToolGrant
	GrantsMax int
	PendingID string
}

// SandboxToolGrantPendingID is the grantee id of a grant to an email no
// account has proved yet: a name-based UUID of the email, which no account
// id (random UUIDs) takes. The grant is bound to the account on its first
// use, so the owner learns nothing about whether the email has an account.
func SandboxToolGrantPendingID(email string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale:sandbox-tool-grant:"+strings.ToLower(strings.TrimSpace(email)))).String()
}

// BindSandboxToolGrant makes grant id, pending under pendingID, the grant
// of accountID. ErrNotFound: it is no longer pending.
func (s *Store) BindSandboxToolGrant(ctx context.Context, id, pendingID, accountID string) error {
	if !isUUID(id) || !isUUID(pendingID) || !isUUID(accountID) {
		return ErrNotFound
	}
	n, err := s.q.BindSandboxToolGrant(ctx, s.pool, sqlc.BindSandboxToolGrantParams{ID: id, PendingID: pendingID, GranteeID: accountID})
	if err != nil {
		return fmt.Errorf("bind tool grant: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// GrantSandboxTool records a grant, replacing the grantee's live one.
func (s *Store) GrantSandboxTool(ctx context.Context, a SandboxToolGrantCreate) (SandboxToolGrant, error) {
	if !isUUID(a.ToolID) || !isUUID(a.GranteeID) {
		return SandboxToolGrant{}, ErrNotFound
	}
	var id string
	err := s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		replaced, err := s.q.ReplaceSandboxToolGrant(ctx, tx, sqlc.ReplaceSandboxToolGrantParams{ToolID: a.ToolID,
			GranteeKind: a.GranteeKind, GranteeID: a.GranteeID, PendingID: a.PendingID})
		if err != nil {
			return fmt.Errorf("replace tool grant: %w", err)
		}
		if replaced == 0 {
			n, err := s.q.CountSandboxToolGrants(ctx, tx, a.ToolID)
			if err != nil {
				return fmt.Errorf("count tool grants: %w", err)
			}
			if int(n) >= a.GrantsMax {
				return &LimitError{Limit: "SandboxToolGrantsMax", Max: a.GrantsMax, Observed: int(n) + 1}
			}
		}
		id, err = s.q.InsertSandboxToolGrant(ctx, tx, sqlc.InsertSandboxToolGrantParams{ToolID: a.ToolID, AccountID: a.AccountID,
			GranteeKind: a.GranteeKind, GranteeID: a.GranteeID, GranteeLabel: a.GranteeLabel,
			MinVersion: int32(a.MinVersion), MaxVersion: int32(a.MaxVersion), CallsPerDay: int32(a.CallsPerDay), //nolint:gosec // G115: bounded by the API.
			ExpiresAt: pgtype.Timestamptz{Time: a.ExpiresAt, Valid: true}, PriceMillicents: priceArg(a.PriceMillicents)})
		if err != nil {
			return fmt.Errorf("insert tool grant: %w", err)
		}
		return nil
	})
	if err != nil {
		return SandboxToolGrant{}, err
	}
	grants, err := s.SandboxToolGrants(ctx, a.ToolID)
	if err != nil {
		return SandboxToolGrant{}, err
	}
	for _, g := range grants {
		if g.ID == id {
			return g, nil
		}
	}
	return SandboxToolGrant{}, ErrNotFound
}

// SandboxToolGrants lists a tool's live grants, newest first.
func (s *Store) SandboxToolGrants(ctx context.Context, toolID string) ([]SandboxToolGrant, error) {
	if !isUUID(toolID) {
		return nil, nil
	}
	rows, err := s.q.ListSandboxToolGrants(ctx, s.pool, toolID)
	if err != nil {
		return nil, fmt.Errorf("list tool grants: %w", err)
	}
	out := make([]SandboxToolGrant, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxToolGrant{ID: r.ID, ToolID: r.ToolID, ToolName: r.ToolName, AccountID: r.AccountID,
			GranteeKind: r.GranteeKind, GranteeID: r.GranteeID, GranteeLabel: r.GranteeLabel, MinVersion: int(r.MinVersion),
			MaxVersion: int(r.MaxVersion), CallsPerDay: int(r.CallsPerDay), ExpiresAt: r.ExpiresAt.Time.UTC(),
			PriceMillicents: grantPrice(r.PriceMillicents),
			CreatedAt:       r.CreatedAt.Time.UTC()})
	}
	return out, nil
}

// RevokeSandboxToolGrant revokes one of the owner's live grants of tool.
func (s *Store) RevokeSandboxToolGrant(ctx context.Context, accountID, toolID, id string) error {
	if !isUUID(toolID) || !isUUID(id) {
		return ErrNotFound
	}
	_, err := s.q.RevokeSandboxToolGrant(ctx, s.pool, sqlc.RevokeSandboxToolGrantParams{ID: id, ToolID: toolID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("revoke tool grant: %w", err)
	}
	return nil
}

// GrantedSandboxTools lists the live grants to callerID, or to any of
// orgIDs, of other accounts' live tools.
func (s *Store) GrantedSandboxTools(ctx context.Context, callerID string, orgIDs []string) ([]SandboxToolGrant, error) {
	ids := make([]pgtype.UUID, 0, len(orgIDs)+1)
	for _, id := range append([]string{callerID}, orgIDs...) {
		u, err := uuid.Parse(id)
		if err != nil {
			continue
		}
		ids = append(ids, pgtype.UUID{Bytes: u, Valid: true})
	}
	rows, err := s.q.GrantedSandboxTools(ctx, s.pool, sqlc.GrantedSandboxToolsParams{GranteeIds: ids, CallerAccountID: callerID})
	if err != nil {
		return nil, fmt.Errorf("list granted tools: %w", err)
	}
	out := make([]SandboxToolGrant, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxToolGrant{ID: r.ID, ToolID: r.ToolID, ToolName: r.ToolName, AccountID: r.AccountID,
			GranteeKind: r.GranteeKind, GranteeID: r.GranteeID, GranteeLabel: r.GranteeLabel, MinVersion: int(r.MinVersion),
			MaxVersion: int(r.MaxVersion), CallsPerDay: int(r.CallsPerDay), ExpiresAt: r.ExpiresAt.Time.UTC(),
			PriceMillicents: grantPrice(r.PriceMillicents),
			CreatedAt:       r.CreatedAt.Time.UTC()})
	}
	return out, nil
}

// priceArg is a grant price for InsertSandboxToolGrant: -1 for none.
func priceArg(p *int64) int64 {
	if p == nil {
		return -1
	}
	return *p
}
