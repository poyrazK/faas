package agents

import (
	"context"
	"errors"
	"fmt"
	"net/netip"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxPrivateNameTaken means another session of the group holds the name.
var ErrSandboxPrivateNameTaken = errors.New("sandbox private name taken")

// SandboxPrivateAppError is an app a session may not name. Field is the list
// it is in, private.apps when empty.
type SandboxPrivateAppError struct{ App, Field string }

func (e *SandboxPrivateAppError) Error() string {
	return fmt.Sprintf("app %q is unavailable to sandboxes", e.App)
}

// insertSandboxPrivate stores a new session's private access within the
// account's lock.
func (s *Store) insertSandboxPrivate(ctx context.Context, tx pgx.Tx, a SandboxAdmission, id string) error {
	if a.Private == nil {
		return nil
	}
	for _, app := range a.Private.Apps {
		n, err := s.q.InsertSandboxPrivateApp(ctx, tx, sqlc.InsertSandboxPrivateAppParams{SessionID: id, Environment: app.Environment,
			IssuerKeyID: a.CLIAppIssuerKeyID, IssuedByAccountSession: a.CLIAppIssuerKeyID == "", Slug: app.App, AccountID: a.AccountID,
			ReadableOrgApps: a.ReadableOrgApps})
		if err != nil {
			return fmt.Errorf("grant sandbox private app: %w", err)
		}
		if n == 0 {
			return &SandboxPrivateAppError{App: app.App}
		}
	}
	for _, caller := range a.Private.Callers {
		if err := s.insertSandboxCaller(ctx, tx, a, id, caller); err != nil {
			return err
		}
	}
	if a.Private.Group == "" {
		return nil
	}
	use, err := s.q.SandboxPrivateGroupUse(ctx, tx, sqlc.SandboxPrivateGroupUseParams{Name: a.Private.Name, AccountID: a.AccountID,
		GroupName: a.Private.Group, TenantID: a.TenantID})
	switch {
	case err != nil:
		return fmt.Errorf("read sandbox private group: %w", err)
	case use.NameTaken:
		return ErrSandboxPrivateNameTaken
	case int(use.Members) >= api.SandboxPrivateGroupMax:
		return &LimitError{Limit: "SandboxPrivateGroupMax", Max: api.SandboxPrivateGroupMax, Observed: int(use.Members)}
	}
	if err := s.q.InsertSandboxPrivateMember(ctx, tx, sqlc.InsertSandboxPrivateMemberParams{SessionID: id, AccountID: a.AccountID,
		GroupName: a.Private.Group, Name: a.Private.Name}); err != nil {
		return fmt.Errorf("join sandbox private group: %w", err)
	}
	return nil
}

// sandboxCallerAddressTries bounds the addresses tried for one caller. An
// app's addresses are handed out in turn, so one is taken only by a session
// that outlived 32,000 others or by an app older than the split of the block.
const sandboxCallerAddressTries = 64

// insertSandboxCaller lets an app environment connect to a new session, at an
// address of its own.
func (s *Store) insertSandboxCaller(ctx context.Context, tx pgx.Tx, a SandboxAdmission, id string, caller api.SandboxPrivateCaller) error {
	for range sandboxCallerAddressTries {
		next, err := s.q.LockSandboxCallerApp(ctx, tx, sqlc.LockSandboxCallerAppParams{Slug: caller.App, AccountID: a.AccountID,
			ReadableOrgApps: a.ReadableOrgApps, MinIndex: api.SandboxAddressIndexMin, MaxIndex: api.ServiceAddressIndexMax})
		if errors.Is(err, pgx.ErrNoRows) {
			return &SandboxPrivateAppError{App: caller.App, Field: "private.callers"}
		}
		if err != nil {
			return fmt.Errorf("choose sandbox caller address: %w", err)
		}
		if _, err := s.q.FreeSandboxCallerAddress(ctx, tx, sqlc.FreeSandboxCallerAddressParams{AppID: next.AppID, AddressIndex: next.NextIndex}); err != nil {
			return fmt.Errorf("free sandbox caller address: %w", err)
		}
		n, err := s.q.InsertSandboxPrivateCaller(ctx, tx, sqlc.InsertSandboxPrivateCallerParams{SessionID: id, AppID: next.AppID,
			Environment: caller.Environment, AddressIndex: next.NextIndex, IssuerKeyID: a.CLIAppIssuerKeyID, IssuedByAccountSession: a.CLIAppIssuerKeyID == ""})
		if err != nil {
			return fmt.Errorf("grant sandbox caller: %w", err)
		}
		if n > 0 {
			return nil
		}
	}
	return fmt.Errorf("grant sandbox caller: app %q has no free address in %d tries", caller.App, sandboxCallerAddressTries)
}

// sandboxPrivate reads a session's private access, nil for none.
func (s *Store) sandboxPrivate(ctx context.Context, db sqlc.DBTX, id string) (*api.SandboxPrivate, error) {
	var out api.SandboxPrivate
	apps, err := s.q.SandboxPrivateApps(ctx, db, id)
	if err != nil {
		return nil, fmt.Errorf("read sandbox private apps: %w", err)
	}
	for _, a := range apps {
		out.Apps = append(out.Apps, api.SandboxPrivateApp{App: a.Slug, Environment: a.Environment, Host: api.SandboxPrivateAppHost(a.Slug, a.Environment)})
	}
	callers, err := s.q.SandboxPrivateCallers(ctx, db, id)
	if err != nil {
		return nil, fmt.Errorf("read sandbox private callers: %w", err)
	}
	for _, c := range callers {
		out.Callers = append(out.Callers, api.SandboxPrivateCaller{App: c.Slug, Environment: c.Environment})
		out.Host = api.SandboxPrivateSessionHost(id)
	}
	member, err := s.q.SandboxPrivateMember(ctx, db, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read sandbox private group: %w", err)
	}
	out.Group, out.Name = member.GroupName, member.Name
	if len(out.Apps) == 0 && len(out.Callers) == 0 && out.Group == "" {
		return nil, nil
	}
	return &out, nil
}

// SandboxPrivateDomains are the names the session's guest resolves: its
// apps' hosts and, in a group, the group's wildcard.
func (s *Store) SandboxPrivateDomains(ctx context.Context, sandboxID string) ([]string, error) {
	p, err := s.sandboxPrivate(ctx, s.pool, sandboxID)
	if err != nil || p == nil {
		return nil, err
	}
	var out []string
	for _, a := range p.Apps {
		out = append(out, a.Host)
	}
	if p.Group != "" {
		out = append(out, api.SandboxPrivateGroupWildcard)
	}
	return out, nil
}

// SandboxPrivateDial is a private connection of the session vmmd attests on
// a node and instance: to an app environment, or to a peer of its group.
type SandboxPrivateDial struct {
	SandboxID, AccountID, NodeID, Instance string
	App, Environment                       string
	Peer                                   string
}

// SandboxPrivateTarget is what a dial reaches. AppID is empty for an app the
// session was not given, PeerID for a peer that is not there. TenantID is the
// platform tenant of the calling session, empty for the account's own.
type SandboxPrivateTarget struct {
	AppID, TenantID                           string
	PeerID, PeerState, PeerNode, PeerInstance string
}

// ResolveSandboxPrivate checks the caller's placement and returns the dial's
// target. ErrNotFound means the caller is not that session.
func (s *Store) ResolveSandboxPrivate(ctx context.Context, d SandboxPrivateDial) (SandboxPrivateTarget, error) {
	if !isUUID(d.SandboxID) || !isUUID(d.AccountID) {
		return SandboxPrivateTarget{}, ErrNotFound
	}
	row, err := s.q.ResolveSandboxPrivate(ctx, s.pool, sqlc.ResolveSandboxPrivateParams{AppSlug: d.App, Environment: d.Environment, PeerName: d.Peer,
		SessionID: d.SandboxID, AccountID: d.AccountID, NodeID: d.NodeID, InstanceID: d.Instance, PersonKeyLabels: personKeyLabels()})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxPrivateTarget{}, ErrNotFound
	}
	if err != nil {
		return SandboxPrivateTarget{}, fmt.Errorf("resolve sandbox private access: %w", err)
	}
	return SandboxPrivateTarget{AppID: row.AppID, TenantID: row.TenantID, PeerID: row.PeerID, PeerState: row.PeerState, PeerNode: row.PeerNodeID, PeerInstance: row.PeerInstanceID}, nil
}

// personKeyLabels are the keys an interactive sign-in mints, which act as the
// person: only they reach an organization's apps the person belongs to. See
// middleware.LoginKeyActsAsPerson.
func personKeyLabels() []string { return []string{api.CLILoginKeyLabel, api.SignInKeyLabel} }

// SandboxCallerDial is an app's connection to a session: the calling
// deployment's app and environment, and the address it dialled or, for a name
// lookup, the session's id.
type SandboxCallerDial struct {
	AppID, Environment string
	Address            netip.Addr
	SandboxID          string
}

// SandboxCallerTarget is the session such a dial reaches.
type SandboxCallerTarget struct {
	SandboxID, AccountID    string
	Address                 netip.Addr
	State, NodeID, Instance string
}

// ResolveSandboxCaller returns the session that let the app's environment in.
// ErrNotFound means none did, or that its access has ended.
func (s *Store) ResolveSandboxCaller(ctx context.Context, d SandboxCallerDial) (SandboxCallerTarget, error) {
	index, ok := api.ServiceAddressIndexOf(d.Address)
	if !isUUID(d.AppID) || !ok && !isUUID(d.SandboxID) {
		return SandboxCallerTarget{}, ErrNotFound
	}
	row, err := s.q.ResolveSandboxCaller(ctx, s.pool, sqlc.ResolveSandboxCallerParams{AppID: d.AppID, Environment: d.Environment,
		AddressIndex: int32(index), SessionID: d.SandboxID, PersonKeyLabels: personKeyLabels()}) //nolint:gosec // G115: at most 65534.
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxCallerTarget{}, ErrNotFound
	}
	if err != nil {
		return SandboxCallerTarget{}, fmt.Errorf("resolve sandbox caller: %w", err)
	}
	address, ok := api.ServiceAddressForIndex(int(row.AddressIndex))
	if !ok {
		return SandboxCallerTarget{}, ErrNotFound
	}
	return SandboxCallerTarget{SandboxID: row.SandboxID, AccountID: row.AccountID, Address: address, State: row.State,
		NodeID: row.NodeID, Instance: row.InstanceID}, nil
}
