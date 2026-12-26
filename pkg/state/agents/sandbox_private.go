package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxPrivateNameTaken means another session of the group holds the name.
var ErrSandboxPrivateNameTaken = errors.New("sandbox private name taken")

// SandboxPrivateAppError is an app a session may not name.
type SandboxPrivateAppError struct{ App string }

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
			IssuerKeyID: a.CLIAppIssuerKeyID, IssuedByAccountSession: a.CLIAppIssuerKeyID == "", Slug: app.App, AccountID: a.AccountID})
		if err != nil {
			return fmt.Errorf("grant sandbox private app: %w", err)
		}
		if n == 0 {
			return &SandboxPrivateAppError{App: app.App}
		}
	}
	if err := s.insertSandboxServices(ctx, tx, a, id); err != nil {
		return err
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
	if out.Connectors, err = s.sandboxServices(ctx, db, id); err != nil {
		return nil, err
	}
	member, err := s.q.SandboxPrivateMember(ctx, db, id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read sandbox private group: %w", err)
	}
	out.Group, out.Name = member.GroupName, member.Name
	if len(out.Apps) == 0 && out.Group == "" && len(out.Connectors) == 0 {
		return nil, nil
	}
	return &out, nil
}

// SandboxPrivateDomains are the names the session's guest resolves: its
// apps' hosts, its connectors' services and, in a group, the group's wildcard.
func (s *Store) SandboxPrivateDomains(ctx context.Context, sandboxID string) ([]string, error) {
	p, err := s.sandboxPrivate(ctx, s.pool, sandboxID)
	if err != nil || p == nil {
		return nil, err
	}
	var out []string
	for _, a := range p.Apps {
		out = append(out, a.Host)
	}
	for _, c := range p.Connectors {
		out = append(out, c.Hosts...)
	}
	if p.Group != "" {
		out = append(out, api.SandboxPrivateGroupWildcard)
	}
	return out, nil
}

// SandboxPrivateDial is a private connection of the session vmmd attests on
// a node and instance: to an app environment, a peer of its group, or a
// connector's service.
type SandboxPrivateDial struct {
	SandboxID, AccountID, NodeID, Instance string
	App, Environment                       string
	Peer                                   string
	Service, Connector                     string
}

// SandboxPrivateTarget is what a dial reaches. AppID is empty for an app the
// session was not given, PeerID for a peer that is not there.
type SandboxPrivateTarget struct {
	AppID                                     string
	PeerID, PeerState, PeerNode, PeerInstance string
}

// ResolveSandboxPrivate checks the caller's placement and returns the dial's
// target. ErrNotFound means the caller is not that session.
func (s *Store) ResolveSandboxPrivate(ctx context.Context, d SandboxPrivateDial) (SandboxPrivateTarget, error) {
	if !isUUID(d.SandboxID) || !isUUID(d.AccountID) {
		return SandboxPrivateTarget{}, ErrNotFound
	}
	row, err := s.q.ResolveSandboxPrivate(ctx, s.pool, sqlc.ResolveSandboxPrivateParams{AppSlug: d.App, Environment: d.Environment, PeerName: d.Peer,
		SessionID: d.SandboxID, AccountID: d.AccountID, NodeID: d.NodeID, InstanceID: d.Instance})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxPrivateTarget{}, ErrNotFound
	}
	if err != nil {
		return SandboxPrivateTarget{}, fmt.Errorf("resolve sandbox private access: %w", err)
	}
	return SandboxPrivateTarget{AppID: row.AppID, PeerID: row.PeerID, PeerState: row.PeerState, PeerNode: row.PeerNodeID, PeerInstance: row.PeerInstanceID}, nil
}
