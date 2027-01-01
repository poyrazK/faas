package agents

// Named network policies (ADR-20261230143000): egress rules an account names
// once and gives to many web sandbox sessions. apid writes them. A session
// records the revision its rules were computed from, and apid computes them
// again for the sessions behind.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrNetworkPolicyInUse refuses deleting a policy that a session not yet
// ended, or a saved checkpoint, uses.
var ErrNetworkPolicyInUse = errors.New("agents: a session that has not ended or a saved checkpoint uses this network policy")

// ErrNetworkPolicyGone refuses giving a session a policy that was deleted
// after apid resolved its name.
var ErrNetworkPolicyGone = errors.New("agents: the session's network policy was deleted")

// NetworkPolicy is a named policy's rules at one revision. Report only
// reports what they would refuse.
type NetworkPolicy struct {
	ID       string
	Name     string
	Allow    []string
	Deny     []string
	Report   bool
	Revision int64
	// UploadLimitMB is the most a session on the policy may send to the
	// internet; 0 is no limit (ADR-20270101090000).
	UploadLimitMB int
}

// params are the policy columns of a session that uses p, or no policy.
func (p *NetworkPolicy) params() (pgtype.Text, int64) {
	if p == nil {
		return pgtype.Text{}, 0
	}
	return optText(p.ID), p.Revision
}

// SandboxOwnEgress are the rules a session gave itself, which narrow its
// account's and its named policy.
type SandboxOwnEgress struct {
	Allow  []string
	Deny   []string
	Report bool
	// UploadLimitMB is the session's own upload limit, also without a named
	// policy; 0 is none (ADR-20270101090000).
	UploadLimitMB int
}

// SandboxPolicyRules are the rules Policy gives sessions about to start from
// another's memory. They replace those copied from the source when the source
// has rules of an older revision of Policy.
type SandboxPolicyRules struct {
	Policy                              NetworkPolicy
	EgressAllow, EgressDeny             []string
	EgressReportAllow, EgressReportDeny []string
	UploadLimitMB                       int
}

// setPolicyRules gives the sessions ids, just inserted in tx, the rules r.
func (s *Store) setPolicyRules(ctx context.Context, tx pgx.Tx, ids []string, r *SandboxPolicyRules) error {
	if r == nil {
		return nil
	}
	if _, err := s.q.SetNewSandboxPolicyRules(ctx, tx, sqlc.SetNewSandboxPolicyRulesParams{SessionIds: ids, PolicyID: r.Policy.ID,
		PolicyRevision: r.Policy.Revision, EgressAllow: optRules(r.EgressAllow), EgressDeny: optRules(r.EgressDeny),
		EgressReportAllow: optRules(r.EgressReportAllow), EgressReportDeny: optRules(r.EgressReportDeny), UploadLimitMb: optInt(r.UploadLimitMB)}); err != nil {
		return fmt.Errorf("set the sessions' network policy rules: %w", err)
	}
	return nil
}

// NetworkPolicyInfo is a policy as its account sees it, with how many
// sessions use it and how many of those do not run its current rules yet.
type NetworkPolicyInfo struct {
	NetworkPolicy
	Active, Pending      int64
	CreatedAt, UpdatedAt time.Time
}

// PutNetworkPolicy creates or replaces the account's policy called p.Name,
// within max policies.
func (s *Store) PutNetworkPolicy(ctx context.Context, accountID string, p NetworkPolicy, max int) (NetworkPolicyInfo, error) {
	enforcement := api.SandboxEnforcementEnforce
	if p.Report {
		enforcement = api.SandboxEnforcementReport
	}
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.CountOtherSandboxNetworkPolicies(ctx, tx, sqlc.CountOtherSandboxNetworkPoliciesParams{Name: p.Name, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("count network policies: %w", err)
		}
		// An account past its plan's count, after a downgrade, still edits
		// the policies it has.
		if !n.Present && int(n.Others) >= max {
			return &LimitError{Limit: "SandboxNetworkPoliciesMax", Max: max, Observed: int(n.Others)}
		}
		if _, err := s.q.PutSandboxNetworkPolicy(ctx, tx, sqlc.PutSandboxNetworkPolicyParams{AccountID: accountID, Name: p.Name,
			AllowRules: nonNilRules(p.Allow), DenyRules: nonNilRules(p.Deny), Enforcement: enforcement, UploadLimitMb: optInt(p.UploadLimitMB)}); err != nil {
			return fmt.Errorf("put network policy: %w", err)
		}
		return nil
	})
	if err != nil {
		return NetworkPolicyInfo{}, err
	}
	return s.NetworkPolicyInfo(ctx, accountID, p.Name)
}

func nonNilRules(rules []string) []string {
	if rules == nil {
		return []string{}
	}
	return rules
}

// NetworkPolicies lists an account's policies by name.
func (s *Store) NetworkPolicies(ctx context.Context, accountID string) ([]NetworkPolicyInfo, error) {
	return s.networkPolicies(ctx, accountID, "")
}

// NetworkPolicyInfo reads the account's policy called name.
func (s *Store) NetworkPolicyInfo(ctx context.Context, accountID, name string) (NetworkPolicyInfo, error) {
	if name == "" {
		return NetworkPolicyInfo{}, ErrNotFound
	}
	list, err := s.networkPolicies(ctx, accountID, name)
	if err != nil {
		return NetworkPolicyInfo{}, err
	}
	if len(list) == 0 {
		return NetworkPolicyInfo{}, ErrNotFound
	}
	return list[0], nil
}

func (s *Store) networkPolicies(ctx context.Context, accountID, name string) ([]NetworkPolicyInfo, error) {
	rows, err := s.q.ListSandboxNetworkPolicies(ctx, s.pool, sqlc.ListSandboxNetworkPoliciesParams{AccountID: accountID, Name: optText(name)})
	if err != nil {
		return nil, fmt.Errorf("list network policies: %w", err)
	}
	out := make([]NetworkPolicyInfo, 0, len(rows))
	for _, r := range rows {
		out = append(out, NetworkPolicyInfo{NetworkPolicy: NetworkPolicy{ID: r.ID, Name: r.Name, Allow: r.AllowRules, Deny: r.DenyRules,
			Report: r.Enforcement == api.SandboxEnforcementReport, Revision: r.Revision, UploadLimitMB: int(r.UploadLimitMb)},
			Active: r.Active, Pending: r.Pending, CreatedAt: r.CreatedAt.Time.UTC(), UpdatedAt: r.UpdatedAt.Time.UTC()})
	}
	return out, nil
}

// NetworkPolicy reads the rules of the account's policy called name.
func (s *Store) NetworkPolicy(ctx context.Context, accountID, name string) (NetworkPolicy, error) {
	r, err := s.q.GetSandboxNetworkPolicy(ctx, s.pool, sqlc.GetSandboxNetworkPolicyParams{AccountID: accountID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return NetworkPolicy{}, ErrNotFound
	}
	if err != nil {
		return NetworkPolicy{}, fmt.Errorf("read network policy: %w", err)
	}
	return NetworkPolicy{ID: r.ID, Name: r.Name, Allow: r.AllowRules, Deny: r.DenyRules,
		Report: r.Enforcement == api.SandboxEnforcementReport, Revision: r.Revision, UploadLimitMB: int(r.UploadLimitMb)}, nil
}

// DeleteNetworkPolicy removes a policy no live session or checkpoint uses.
func (s *Store) DeleteNetworkPolicy(ctx context.Context, accountID, name string) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.DeleteSandboxNetworkPolicy(ctx, tx, sqlc.DeleteSandboxNetworkPolicyParams{AccountID: accountID, Name: name})
		if err != nil {
			return fmt.Errorf("delete network policy: %w", err)
		}
		if n == 1 {
			return nil
		}
		found, err := s.q.CountOtherSandboxNetworkPolicies(ctx, tx, sqlc.CountOtherSandboxNetworkPoliciesParams{Name: name, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("check network policy: %w", err)
		}
		if found.Present {
			return ErrNetworkPolicyInUse
		}
		return ErrNotFound
	})
}

// networkPolicyPresent refuses a policy that is gone. The caller holds the
// account's lock, which delete also takes.
func (s *Store) networkPolicyPresent(ctx context.Context, tx pgx.Tx, accountID string, p *NetworkPolicy) error {
	if p == nil {
		return nil
	}
	present, err := s.q.SandboxNetworkPolicyExists(ctx, tx, sqlc.SandboxNetworkPolicyExistsParams{ID: p.ID, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("check network policy: %w", err)
	}
	if !present {
		return ErrNetworkPolicyGone
	}
	return nil
}

// updateSandboxNetwork writes a network change, under the account's lock
// when the session keeps or takes a named policy.
func (s *Store) updateSandboxNetwork(ctx context.Context, accountID string, p *NetworkPolicy,
	params sqlc.UpdateSandboxSessionNetworkParams) (row sqlc.UpdateSandboxSessionNetworkRow, err error) {
	if p == nil {
		return s.q.UpdateSandboxSessionNetwork(ctx, s.pool, params)
	}
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		if err := s.networkPolicyPresent(ctx, tx, accountID, p); err != nil {
			return err
		}
		var err error
		row, err = s.q.UpdateSandboxSessionNetwork(ctx, tx, params)
		return err
	})
	return row, err
}

// SandboxBehindPolicy is a session whose rules were computed from an older
// revision of its named policy.
type SandboxBehindPolicy struct{ ID, AccountID string }

// SandboxesBehindNetworkPolicy lists up to max of them in id order after the
// session called after; "" starts at the first.
func (s *Store) SandboxesBehindNetworkPolicy(ctx context.Context, after string, max int) ([]SandboxBehindPolicy, error) {
	if after == "" {
		after = "00000000-0000-0000-0000-000000000000"
	}
	rows, err := s.q.ListSandboxesBehindNetworkPolicy(ctx, s.pool, sqlc.ListSandboxesBehindNetworkPolicyParams{AfterID: after, MaxRows: int32(max)})
	if err != nil {
		return nil, fmt.Errorf("list sandboxes behind their network policy: %w", err)
	}
	out := make([]SandboxBehindPolicy, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxBehindPolicy{ID: r.ID, AccountID: r.AccountID})
	}
	return out, nil
}

// MarkSandboxNetworkPolicy records that session id, still at network
// revision, already has the rules p gives it.
func (s *Store) MarkSandboxNetworkPolicy(ctx context.Context, accountID, id string, revision int64, p NetworkPolicy) error {
	n, err := s.q.MarkSandboxNetworkPolicyRevision(ctx, s.pool, sqlc.MarkSandboxNetworkPolicyRevisionParams{PolicyRevision: p.Revision,
		SessionID: id, AccountID: accountID, ExpectedRevision: revision, PolicyID: p.ID})
	if err != nil {
		return fmt.Errorf("mark sandbox network policy: %w", err)
	}
	if n == 0 {
		return ErrSandboxNetworkConflict
	}
	return nil
}
