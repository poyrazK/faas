package state

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// EffectiveStaticEgressIP is the app's pin when its account's plan allows
// static egress, nil otherwise. A downgrade keeps the recorded pin (an
// upgrade restores it) but the app leaves through shared egress meanwhile.
// schedd's wake spec and vmmd's intent read both use this one rule.
func EffectiveStaticEgressIP(app App, plan api.Plan) *netip.Addr {
	if app.StaticEgressIP == nil || !plan.StaticEgressIPAllowed() {
		return nil
	}
	ip := *app.StaticEgressIP
	return &ip
}

// StaticEgressAddress is one operator-provisioned additional public IPv4
// address (ADR-20261128090000). The provider routes it to NodeID; AccountID
// is the tenant it is assigned to, empty while unassigned. PinnedAppID names
// the live app currently pinning it, if any (read-only projection).
type StaticEgressAddress struct {
	IP        netip.Addr
	NodeID    string
	NodeName  string
	AccountID string
	Note      string
	// Kind is what the address is for (ADR-20261220090000 §2); empty
	// means StaticEgressKindApp.
	Kind        string
	PinnedAppID string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ErrStaticEgressAddressPinned refuses a removal, or a reassignment to
// another account, while a live app still pins the address.
var ErrStaticEgressAddressPinned = errors.New("state: static egress address is pinned by a live app")

// StaticEgressAddressStore is the inventory surface. apid writes it on an
// operator's behalf; vmmd reads its node's assigned rows and schedd reads
// the node that holds a pinned address.
type StaticEgressAddressStore interface {
	ListStaticEgressAddresses(ctx context.Context) ([]StaticEgressAddress, error)
	StaticEgressAddressByIP(ctx context.Context, ip netip.Addr) (StaticEgressAddress, error)
	AddStaticEgressAddress(ctx context.Context, addr StaticEgressAddress) error
	UpdateStaticEgressAddress(ctx context.Context, addr StaticEgressAddress) error
	RemoveStaticEgressAddress(ctx context.Context, ip netip.Addr) error
	AssignedStaticEgressAddressesForNode(ctx context.Context, nodeID string) ([]StaticEgressIPGrant, error)
	StaticEgressAddressesForAccount(ctx context.Context, accountID string) ([]netip.Addr, error)
	StaticEgressAddressNodeIDs(ctx context.Context, accountID string, ip netip.Addr) ([]string, error)
	ReleaseDeletedAppStaticEgressPins(ctx context.Context, ip netip.Addr) (int64, error)
}

// The kinds of static egress address (ADR-20261220090000 §2).
const (
	// StaticEgressKindApp is an address apps pin (ADR-20261128090000).
	StaticEgressKindApp = "app"
	// StaticEgressKindSandboxPool is a compute node's own address in the
	// published pool sandbox sessions ask for with static_egress "shared".
	StaticEgressKindSandboxPool = "sandbox_pool"
	// StaticEgressKindSandboxDedicated is an account's own address for its
	// sandbox sessions (static_egress "dedicated").
	StaticEgressKindSandboxDedicated = "sandbox_dedicated"
)

// staticEgressKind is addr's kind, app when unset.
func staticEgressKind(addr StaticEgressAddress) string {
	if addr.Kind == "" {
		return StaticEgressKindApp
	}
	return addr.Kind
}

// SandboxStaticEgressStore reads the addresses sandbox sessions may leave
// from (ADR-20261220090000): the shared pool and accountID's dedicated
// addresses. *PgStore and *MemStore implement it.
type SandboxStaticEgressStore interface {
	SandboxStaticEgressAddresses(ctx context.Context, accountID string) ([]StaticEgressAddress, error)
}

func validateStaticEgressAddress(addr StaticEgressAddress) error {
	switch staticEgressKind(addr) {
	case StaticEgressKindApp:
	case StaticEgressKindSandboxPool:
		if addr.AccountID != "" {
			return fmt.Errorf("state: a sandbox pool address is shared and takes no account")
		}
	case StaticEgressKindSandboxDedicated:
		if addr.AccountID == "" {
			return fmt.Errorf("state: a dedicated sandbox address needs an account")
		}
	default:
		return fmt.Errorf("state: static egress address kind %q is not app, sandbox_pool or sandbox_dedicated", addr.Kind)
	}
	// ADR-20261220090000 §4: only the published pool names IPv6 addresses.
	if !addr.IP.Is4() && staticEgressKind(addr) != StaticEgressKindSandboxPool {
		return fmt.Errorf("state: a static egress address that is not in the sandbox pool must be IPv4")
	}
	if err := api.ValidateStaticEgressInventoryIP(addr.IP); err != nil && !addr.IP.Is4() {
		return fmt.Errorf("state: static egress address: %w", err)
	}
	if strings.TrimSpace(addr.NodeID) == "" {
		return fmt.Errorf("state: static egress address needs a node")
	}
	if len(addr.Note) > 200 {
		return fmt.Errorf("state: static egress address note exceeds 200 bytes")
	}
	return nil
}

func optionalAccountUUID(id string) (pgtype.UUID, error) {
	if id == "" {
		return pgtype.UUID{}, nil
	}
	return parsePgUUID(id)
}

func staticEgressAddressFromRow(ip netip.Addr, node pgtype.UUID, nodeName string, account pgtype.UUID, note, kind string, created, updated pgtype.Timestamptz, pinned string) StaticEgressAddress {
	return StaticEgressAddress{IP: ip, NodeID: pgUUIDString(node), NodeName: nodeName, AccountID: pgUUIDString(account),
		Note: note, Kind: kind, PinnedAppID: pinned, CreatedAt: created.Time, UpdatedAt: updated.Time}
}

func (s *PgStore) ListStaticEgressAddresses(ctx context.Context) ([]StaticEgressAddress, error) {
	rows, err := sqlc.New().ListStaticEgressAddresses(ctx, s.pool)
	if err != nil {
		return nil, fmt.Errorf("state: list static egress addresses: %w", err)
	}
	out := make([]StaticEgressAddress, 0, len(rows))
	for _, r := range rows {
		out = append(out, staticEgressAddressFromRow(r.Ip, r.NodeID, r.NodeName, r.AccountID, r.Note, r.Kind, r.CreatedAt, r.UpdatedAt, r.PinnedAppID))
	}
	return out, nil
}

func (s *PgStore) StaticEgressAddressByIP(ctx context.Context, ip netip.Addr) (StaticEgressAddress, error) {
	r, err := sqlc.New().GetStaticEgressAddress(ctx, s.pool, ip)
	if errors.Is(err, pgx.ErrNoRows) {
		return StaticEgressAddress{}, ErrNotFound
	}
	if err != nil {
		return StaticEgressAddress{}, fmt.Errorf("state: read static egress address: %w", err)
	}
	return staticEgressAddressFromRow(r.Ip, r.NodeID, r.NodeName, r.AccountID, r.Note, r.Kind, r.CreatedAt, r.UpdatedAt, r.PinnedAppID), nil
}

func (s *PgStore) AddStaticEgressAddress(ctx context.Context, addr StaticEgressAddress) error {
	if err := validateStaticEgressAddress(addr); err != nil {
		return err
	}
	node, err := parsePgUUID(addr.NodeID)
	if err != nil {
		return err
	}
	account, err := optionalAccountUUID(addr.AccountID)
	if err != nil {
		return err
	}
	if err := sqlc.New().InsertStaticEgressAddress(ctx, s.pool, sqlc.InsertStaticEgressAddressParams{
		Ip: addr.IP, NodeID: node, AccountID: account, Note: addr.Note, Kind: staticEgressKind(addr)}); err != nil {
		return fmt.Errorf("state: add static egress address: %w", mapErr(err))
	}
	return nil
}

// UpdateStaticEgressAddress moves the address to another node or account.
// A live app's pin follows a node move; it blocks an account change.
func (s *PgStore) UpdateStaticEgressAddress(ctx context.Context, addr StaticEgressAddress) error {
	if err := validateStaticEgressAddress(addr); err != nil {
		return err
	}
	node, err := parsePgUUID(addr.NodeID)
	if err != nil {
		return err
	}
	account, err := optionalAccountUUID(addr.AccountID)
	if err != nil {
		return err
	}
	return s.withStaticEgressAddressGuard(ctx, addr.IP, func(tx pgx.Tx, pinnedAccount string) error {
		if pinnedAccount != "" && pinnedAccount != addr.AccountID {
			return ErrStaticEgressAddressPinned
		}
		n, err := sqlc.New().UpdateStaticEgressAddress(ctx, tx, sqlc.UpdateStaticEgressAddressParams{
			NodeID: node, AccountID: account, Note: addr.Note, Kind: staticEgressKind(addr), Ip: addr.IP})
		if err != nil {
			return fmt.Errorf("state: update static egress address: %w", mapErr(err))
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *PgStore) RemoveStaticEgressAddress(ctx context.Context, ip netip.Addr) error {
	return s.withStaticEgressAddressGuard(ctx, ip, func(tx pgx.Tx, pinnedAccount string) error {
		if pinnedAccount != "" {
			return ErrStaticEgressAddressPinned
		}
		n, err := sqlc.New().DeleteStaticEgressAddress(ctx, tx, ip)
		if err != nil {
			return fmt.Errorf("state: remove static egress address: %w", err)
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// withStaticEgressAddressGuard frees deleted apps' pins on ip, then runs fn
// with the account of the live app still pinning it ("" when none), in one
// transaction holding the address row.
func (s *PgStore) withStaticEgressAddressGuard(ctx context.Context, ip netip.Addr, fn func(pgx.Tx, string) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM static_egress_addresses WHERE ip = $1 FOR UPDATE`, ip); err != nil {
		return fmt.Errorf("state: lock static egress address: %w", err)
	}
	q := sqlc.New()
	if _, err := q.ReleaseDeletedAppStaticEgressPins(ctx, tx, ip); err != nil {
		return fmt.Errorf("state: release deleted app pins: %w", err)
	}
	pinnedAccount := ""
	pin, err := q.LiveAppPinningStaticEgressIP(ctx, tx, ip)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return fmt.Errorf("state: read static egress pin: %w", err)
	default:
		pinnedAccount = pin.AccountID
	}
	if err := fn(tx, pinnedAccount); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PgStore) AssignedStaticEgressAddressesForNode(ctx context.Context, nodeID string) ([]StaticEgressIPGrant, error) {
	node, err := parsePgUUID(nodeID)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New().ListAssignedStaticEgressAddressesForNode(ctx, s.pool, node)
	if err != nil {
		return nil, fmt.Errorf("state: list node static egress addresses: %w", err)
	}
	out := make([]StaticEgressIPGrant, 0, len(rows))
	for _, r := range rows {
		out = append(out, StaticEgressIPGrant{AccountID: r.AccountID, IP: r.Ip})
	}
	return out, nil
}

func (s *PgStore) StaticEgressAddressesForAccount(ctx context.Context, accountID string) ([]netip.Addr, error) {
	account, err := parsePgUUID(accountID)
	if err != nil {
		return nil, err
	}
	ips, err := sqlc.New().ListStaticEgressAddressesForAccount(ctx, s.pool, account)
	if err != nil {
		return nil, fmt.Errorf("state: list account static egress addresses: %w", err)
	}
	return ips, nil
}

func (s *PgStore) StaticEgressAddressNodeIDs(ctx context.Context, accountID string, ip netip.Addr) ([]string, error) {
	account, err := parsePgUUID(accountID)
	if err != nil {
		return nil, err
	}
	nodes, err := sqlc.New().StaticEgressAddressNodeIDs(ctx, s.pool, sqlc.StaticEgressAddressNodeIDsParams{Ip: ip, AccountID: account})
	if err != nil {
		return nil, fmt.Errorf("state: static egress address node: %w", err)
	}
	return nodes, nil
}

// SandboxStaticEgressAddresses lists the sandbox pool and accountID's
// dedicated sandbox addresses.
func (s *PgStore) SandboxStaticEgressAddresses(ctx context.Context, accountID string) ([]StaticEgressAddress, error) {
	account, err := parsePgUUID(accountID)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New().ListSandboxStaticEgressAddresses(ctx, s.pool, account)
	if err != nil {
		return nil, fmt.Errorf("state: list sandbox static egress addresses: %w", err)
	}
	out := make([]StaticEgressAddress, 0, len(rows))
	for _, r := range rows {
		a := StaticEgressAddress{IP: r.Ip, NodeID: r.NodeID, Kind: r.Kind}
		if r.Kind == StaticEgressKindSandboxDedicated {
			a.AccountID = accountID
		}
		out = append(out, a)
	}
	return out, nil
}

func (s *PgStore) ReleaseDeletedAppStaticEgressPins(ctx context.Context, ip netip.Addr) (int64, error) {
	n, err := sqlc.New().ReleaseDeletedAppStaticEgressPins(ctx, s.pool, ip)
	if err != nil {
		return 0, fmt.Errorf("state: release deleted app pins: %w", err)
	}
	return n, nil
}

// --- MemStore ---------------------------------------------------------

func (m *MemStore) staticEgressAddressLocked(a StaticEgressAddress) StaticEgressAddress {
	if n, ok := m.computeNodes[a.NodeID]; ok {
		a.NodeName = n.Name
	}
	a.PinnedAppID = ""
	if app, ok := m.livePinLocked(a.IP); ok {
		a.PinnedAppID = app.ID
	}
	return a
}

func (m *MemStore) livePinLocked(ip netip.Addr) (App, bool) {
	for _, app := range m.apps {
		if app.Status != AppDeleted && app.StaticEgressIP != nil && *app.StaticEgressIP == ip {
			return app, true
		}
	}
	return App{}, false
}

func (m *MemStore) releaseDeletedPinsLocked(ip netip.Addr) int64 {
	var n int64
	for id, app := range m.apps {
		if app.Status == AppDeleted && app.StaticEgressIP != nil && *app.StaticEgressIP == ip {
			app.StaticEgressIP, app.StaticEgressIPSetAt = nil, nil
			m.apps[id] = app
			n++
		}
	}
	return n
}

func (m *MemStore) ListStaticEgressAddresses(ctx context.Context) ([]StaticEgressAddress, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]StaticEgressAddress, 0, len(m.staticEgressAddresses))
	for _, a := range m.staticEgressAddresses {
		out = append(out, m.staticEgressAddressLocked(a))
	}
	slices.SortFunc(out, func(a, b StaticEgressAddress) int { return a.IP.Compare(b.IP) })
	return out, nil
}

func (m *MemStore) StaticEgressAddressByIP(ctx context.Context, ip netip.Addr) (StaticEgressAddress, error) {
	if err := ctx.Err(); err != nil {
		return StaticEgressAddress{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.staticEgressAddresses[ip]
	if !ok {
		return StaticEgressAddress{}, ErrNotFound
	}
	return m.staticEgressAddressLocked(a), nil
}

func (m *MemStore) AddStaticEgressAddress(ctx context.Context, addr StaticEgressAddress) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateStaticEgressAddress(addr); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.computeNodes[addr.NodeID]; !ok {
		return ErrNotFound
	}
	if _, ok := m.staticEgressAddresses[addr.IP]; ok {
		return ErrConflict
	}
	if m.staticEgressAddresses == nil {
		m.staticEgressAddresses = make(map[netip.Addr]StaticEgressAddress)
	}
	now := time.Now().UTC()
	addr.Kind = staticEgressKind(addr)
	addr.CreatedAt, addr.UpdatedAt, addr.NodeName, addr.PinnedAppID = now, now, "", ""
	m.staticEgressAddresses[addr.IP] = addr
	m.recordSandboxDedicatedAssignmentLocked(nil, &addr)
	return nil
}

func (m *MemStore) UpdateStaticEgressAddress(ctx context.Context, addr StaticEgressAddress) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateStaticEgressAddress(addr); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.staticEgressAddresses[addr.IP]
	if !ok {
		return ErrNotFound
	}
	if _, ok := m.computeNodes[addr.NodeID]; !ok {
		return ErrNotFound
	}
	m.releaseDeletedPinsLocked(addr.IP)
	if app, pinned := m.livePinLocked(addr.IP); pinned && app.AccountID != addr.AccountID {
		return ErrStaticEgressAddressPinned
	}
	old := cur
	cur.NodeID, cur.AccountID, cur.Note, cur.Kind, cur.UpdatedAt = addr.NodeID, addr.AccountID, addr.Note, staticEgressKind(addr), time.Now().UTC()
	m.staticEgressAddresses[addr.IP] = cur
	m.recordSandboxDedicatedAssignmentLocked(&old, &cur)
	return nil
}

func (m *MemStore) RemoveStaticEgressAddress(ctx context.Context, ip netip.Addr) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.staticEgressAddresses[ip]
	if !ok {
		return ErrNotFound
	}
	m.releaseDeletedPinsLocked(ip)
	if _, pinned := m.livePinLocked(ip); pinned {
		return ErrStaticEgressAddressPinned
	}
	delete(m.staticEgressAddresses, ip)
	m.recordSandboxDedicatedAssignmentLocked(&old, nil)
	return nil
}

func (m *MemStore) AssignedStaticEgressAddressesForNode(ctx context.Context, nodeID string) ([]StaticEgressIPGrant, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []StaticEgressIPGrant
	for _, a := range m.staticEgressAddresses {
		if a.NodeID == nodeID && a.AccountID != "" && staticEgressKind(a) == StaticEgressKindApp {
			out = append(out, StaticEgressIPGrant{AccountID: a.AccountID, IP: a.IP})
		}
	}
	slices.SortFunc(out, func(a, b StaticEgressIPGrant) int { return a.IP.Compare(b.IP) })
	return out, nil
}

func (m *MemStore) StaticEgressAddressesForAccount(ctx context.Context, accountID string) ([]netip.Addr, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []netip.Addr
	for _, a := range m.staticEgressAddresses {
		if a.AccountID == accountID && staticEgressKind(a) == StaticEgressKindApp {
			out = append(out, a.IP)
		}
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return out, nil
}

func (m *MemStore) StaticEgressAddressNodeIDs(ctx context.Context, accountID string, ip netip.Addr) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if a, ok := m.staticEgressAddresses[ip]; ok && a.AccountID == accountID && accountID != "" && staticEgressKind(a) == StaticEgressKindApp {
		return []string{a.NodeID}, nil
	}
	return nil, nil
}

func (m *MemStore) SandboxStaticEgressAddresses(ctx context.Context, accountID string) ([]StaticEgressAddress, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []StaticEgressAddress
	for _, a := range m.staticEgressAddresses {
		switch staticEgressKind(a) {
		case StaticEgressKindSandboxPool:
		case StaticEgressKindSandboxDedicated:
			if a.AccountID != accountID {
				continue
			}
		default:
			continue
		}
		out = append(out, StaticEgressAddress{IP: a.IP, NodeID: a.NodeID, AccountID: a.AccountID, Kind: a.Kind})
	}
	slices.SortFunc(out, func(a, b StaticEgressAddress) int { return a.IP.Compare(b.IP) })
	return out, nil
}

func (m *MemStore) ReleaseDeletedAppStaticEgressPins(ctx context.Context, ip netip.Addr) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.releaseDeletedPinsLocked(ip), nil
}

func (m *MemStore) staticEgressAddressGrantedLocked(accountID string, ip netip.Addr) bool {
	a, ok := m.staticEgressAddresses[ip]
	return ok && a.AccountID == accountID && staticEgressKind(a) == StaticEgressKindApp
}
