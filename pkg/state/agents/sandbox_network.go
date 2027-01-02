package agents

// Live network updates (ADR-20261210094342 §3): apid replaces a session's
// domain policy and credentials on its row and bumps network_revision;
// agentd reads the policy for the session's VM and records the revision the
// VM runs.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxNetworkRefused: the session has ended, or it runs on a node
// that does not apply live network updates; nothing changed.
var ErrSandboxNetworkRefused = errors.New("agents: sandbox network update refused")

// ErrSandboxNetworkConflict: the session's network changed since the caller
// read it at ExpectedRevision; nothing changed, and the caller reads again.
var ErrSandboxNetworkConflict = errors.New("agents: sandbox network changed concurrently")

// SandboxNetworkChange is a new policy for a session. Credentials change
// only with ReplaceCredentials; then nil sealed credentials remove them.
// ExpectedRevision is the revision the change was built from.
type SandboxNetworkChange struct {
	ExpectedRevision int64
	EgressAllow      []string
	EgressDeny       []string
	// EgressReportAllow and EgressReportDeny are rules only reported
	// (ADR-20261228185458 §6).
	EgressReportAllow []string
	EgressReportDeny  []string
	// NetworkPolicy and OwnEgress replace the session's named policy and its
	// own rules (ADR-20261230143000).
	NetworkPolicy *NetworkPolicy
	OwnEgress     SandboxOwnEgress
	// UploadLimitMB is the upload limit in force; 0 is none
	// (ADR-20270101090000).
	UploadLimitMB      int
	ReplaceCredentials bool
	CredentialsSealed  []byte
	CredentialsSet     string
	Credentials        []api.SandboxCredentialView
}

// SandboxNetworkState is what apid waits on after a change.
type SandboxNetworkState struct {
	State           string
	Revision        int64
	AppliedRevision int64
	LiveUpdate      bool
	// CredentialsUpdate: the running VM can take brokered credentials.
	CredentialsUpdate bool
	// EgressProxied: the session leaves through a customer egress proxy, so
	// its allow list holds no port or range rule (ADR-20261211105334 §2).
	EgressProxied bool
	// IPv6: the running VM has IPv6 egress (ADR-20261213134629).
	IPv6 bool
}

// SandboxNetworkBoot is what a booted VM reports about its network.
type SandboxNetworkBoot struct {
	// Live: the VM's node applies live network updates.
	Live bool
	// Credentials: a live update can give the VM brokered credentials.
	Credentials bool
	// IPv6: the VM has IPv6 egress.
	IPv6 bool
	// UploadLimit: the VM's node limits what it sends to the internet
	// (ADR-20270101090000 §3). Only the agentd that holds the session uses it.
	UploadLimit bool
}

// SandboxNetworkPolicy is the policy agentd sends a session's VM.
type SandboxNetworkPolicy struct {
	Revision          int64
	EgressAllow       []string
	EgressDeny        []string
	CredentialsSealed []byte
	CredentialsSet    string
	UploadLimitMB     int
}

// UpdateSandboxNetwork records c on session id and returns the new revision
// and the session's state, then nudges the agentd replica that holds it.
func (s *Store) UpdateSandboxNetwork(ctx context.Context, accountID, id string, c SandboxNetworkChange) (int64, string, error) {
	params := sqlc.UpdateSandboxSessionNetworkParams{EgressAllow: optRules(c.EgressAllow), EgressDeny: optRules(c.EgressDeny),
		EgressReportAllow: optRules(c.EgressReportAllow), EgressReportDeny: optRules(c.EgressReportDeny),
		ReplaceCredentials: c.ReplaceCredentials, ExpectedRevision: c.ExpectedRevision, SessionID: id, AccountID: accountID,
		AddsCredentials: c.ReplaceCredentials && len(c.CredentialsSealed) > 0,
		OwnEgressAllow:  optRules(c.OwnEgress.Allow), OwnEgressDeny: optRules(c.OwnEgress.Deny), OwnEgressReport: c.OwnEgress.Report,
		UploadLimitMb: optInt(c.UploadLimitMB), OwnUploadLimitMb: optInt(c.OwnEgress.UploadLimitMB)}
	params.NetworkPolicyID, params.NetworkPolicyRevision = c.NetworkPolicy.params()
	if c.ReplaceCredentials && len(c.CredentialsSealed) > 0 {
		views, err := json.Marshal(c.Credentials)
		if err != nil {
			return 0, "", fmt.Errorf("encode sandbox credentials: %w", err)
		}
		params.CredentialsSealed, params.CredentialsSet, params.Credentials = c.CredentialsSealed, optText(c.CredentialsSet), views
	}
	row, err := s.updateSandboxNetwork(ctx, accountID, c.NetworkPolicy, params)
	if errors.Is(err, ErrNetworkPolicyGone) {
		return 0, "", err
	}
	if errors.Is(err, pgx.ErrNoRows) {
		if cur, rerr := s.SandboxNetworkState(ctx, accountID, id); rerr == nil && cur.Revision != c.ExpectedRevision {
			return 0, "", ErrSandboxNetworkConflict
		}
		return 0, "", ErrSandboxNetworkRefused
	}
	if err != nil {
		return 0, "", fmt.Errorf("update sandbox network: %w", err)
	}
	s.nudgeSandboxSession(ctx, id)
	return row.NetworkRevision, row.State, nil
}

// SandboxNetworkState reads session id's network revisions.
func (s *Store) SandboxNetworkState(ctx context.Context, accountID, id string) (SandboxNetworkState, error) {
	row, err := s.q.GetSandboxSessionNetworkState(ctx, s.pool, sqlc.GetSandboxSessionNetworkStateParams{SessionID: id, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxNetworkState{}, ErrNotFound
	}
	if err != nil {
		return SandboxNetworkState{}, fmt.Errorf("read sandbox network state: %w", err)
	}
	return SandboxNetworkState{State: row.State, Revision: row.NetworkRevision, AppliedRevision: row.NetworkAppliedRevision,
		LiveUpdate: row.NetworkLiveUpdate, CredentialsUpdate: row.NetworkCredentialsUpdate, EgressProxied: row.EgressProxied, IPv6: row.NetworkIpv6}, nil
}

// SandboxNetworkPolicy reads the policy of a session agentd holds.
func (s *Store) SandboxNetworkPolicy(ctx context.Context, id, token string) (SandboxNetworkPolicy, error) {
	row, err := s.q.GetSandboxSessionNetworkPolicy(ctx, s.pool, sqlc.GetSandboxSessionNetworkPolicyParams{SessionID: id, LeaseToken: token})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxNetworkPolicy{}, ErrLeaseLost
	}
	if err != nil {
		return SandboxNetworkPolicy{}, fmt.Errorf("read sandbox network policy: %w", err)
	}
	return SandboxNetworkPolicy{Revision: row.NetworkRevision, EgressAllow: row.EgressAllow, EgressDeny: row.EgressDeny,
		CredentialsSealed: row.CredentialsSealed, CredentialsSet: row.CredentialsSet, UploadLimitMB: int(row.UploadLimitMb)}, nil
}

// MarkSandboxNetworkApplied records that the session's VM runs revision.
func (s *Store) MarkSandboxNetworkApplied(ctx context.Context, id, token string, revision int64) error {
	n, err := s.q.MarkSandboxSessionNetworkApplied(ctx, s.pool, sqlc.MarkSandboxSessionNetworkAppliedParams{SessionID: id,
		LeaseToken: token, Revision: revision})
	return fenced(n, err, "mark sandbox network applied")
}

// SetSandboxNetworkLive records whether the session's VM applies live
// network updates, whether those can give it brokered credentials, and
// whether it has IPv6 egress.
func (s *Store) SetSandboxNetworkLive(ctx context.Context, id, token string, boot SandboxNetworkBoot) error {
	n, err := s.q.SetSandboxSessionNetworkLive(ctx, s.pool, sqlc.SetSandboxSessionNetworkLiveParams{SessionID: id, LeaseToken: token,
		Live: boot.Live, Credentials: boot.Live && boot.Credentials, Ipv6: boot.IPv6})
	return fenced(n, err, "set sandbox network live")
}
