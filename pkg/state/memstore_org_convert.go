package state

import (
	"context"
	"maps"
	"slices"
	"sort"
	"time"
)

// ConvertOrgToPersonal mirrors PgStore.ConvertOrgToPersonal over what the
// MemStore models: it runs the moves in a row and restores every map it
// touched when one refuses or the conversion is a dry run. Managed
// PostgreSQL databases live outside the MemStore, so the refusal of a
// database bound to no app (OrgConvertBlockerDatabase) is PostgreSQL-only;
// unbound buckets refuse here too.
func (m *MemStore) ConvertOrgToPersonal(ctx context.Context, req OrgConvertRequest) (OrgConversion, error) {
	if err := validateOrgConvert(req); err != nil {
		return OrgConversion{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return OrgConversion{}, err
	}
	if m.orgConvertOtherMembersLocked(req) {
		return OrgConversion{}, ErrOrgConvertOtherMembers
	}
	if blockers := m.orgConvertForeignLocked(req); len(blockers) > 0 {
		return OrgConversion{}, &OrgResourceMoveBlockedError{Blockers: blockers}
	}
	restore := m.snapshotOrgConvertLocked()
	out, err := m.convertOrgToPersonalLocked(req)
	if err != nil || req.DryRun {
		restore()
	}
	if err != nil {
		return OrgConversion{}, err
	}
	return out, nil
}

func (m *MemStore) convertOrgToPersonalLocked(req OrgConvertRequest) (OrgConversion, error) {
	out := OrgConversion{DryRun: req.DryRun, Moves: []OrgResourceMove{}, RevokedKeys: []OrgConvertedKey{}}
	for _, subject := range m.orgConvertSubjectsLocked(req.OrgID) {
		move, err := m.moveOrgResourcesLocked(req.move(subject))
		if err != nil {
			return OrgConversion{}, &OrgConvertMoveError{Kind: subject.kind, Name: subject.name, Err: err}
		}
		move.SubjectName = subject.name
		if req.DryRun {
			move.DryRun, move.ID, move.CreatedAt = true, "", time.Time{}
		}
		out.Moves = append(out.Moves, move)
	}
	var leftover []OrgResourceMoveBlocker
	for _, b := range m.objectBuckets {
		if b.OrgID == req.OrgID && b.State != "deleted" {
			leftover = append(leftover, OrgResourceMoveBlocker{Kind: OrgConvertBlockerBucket, Name: b.Name})
		}
	}
	if len(leftover) > 0 {
		sort.Slice(leftover, func(i, j int) bool { return leftover[i].Name < leftover[j].Name })
		return OrgConversion{}, &OrgResourceMoveBlockedError{Blockers: leftover}
	}
	now := time.Now().UTC()
	for hash, inv := range m.invitations {
		if inv.OrgID == req.OrgID && inv.ConsumedAt == nil && inv.RevokedAt == nil {
			inv.RevokedAt = &now
			m.invitations[hash] = inv
		}
	}
	ids := slices.Sorted(maps.Keys(m.keys))
	for _, id := range ids {
		key := m.keys[id]
		if key.OrgID != req.OrgID || key.Status == string(APIKeyStatusRevoked) {
			continue
		}
		key.Status = string(APIKeyStatusRevoked)
		if key.RevokedAt == nil {
			key.RevokedAt = &now
		}
		m.keys[id] = key
		out.RevokedKeys = append(out.RevokedKeys, OrgConvertedKey{ID: key.ID, AccountID: key.AccountID, Label: key.Label})
	}
	return out, nil
}

func (m *MemStore) orgConvertOtherMembersLocked(req OrgConvertRequest) bool {
	for k, mem := range m.memberships {
		if k.OrgID == req.OrgID && k.AccountID != req.ActorAccountID && mem.RemovedAt == nil {
			return true
		}
	}
	return false
}

// orgConvertForeignLocked lists the projects and live apps in another
// account's namespace.
func (m *MemStore) orgConvertForeignLocked(req OrgConvertRequest) []OrgResourceMoveBlocker {
	var out []OrgResourceMoveBlocker
	for _, p := range m.projects {
		if p.OrgID == req.OrgID && p.AccountID != req.ActorAccountID {
			out = append(out, OrgResourceMoveBlocker{Kind: OrgConvertBlockerNamespace, Name: "project " + p.Slug})
		}
	}
	for _, app := range m.apps {
		m.ensureAppOrgLocked(&app)
		if app.OrgID == req.OrgID && app.Status != AppDeleted && app.AccountID != req.ActorAccountID {
			out = append(out, OrgResourceMoveBlocker{Kind: OrgConvertBlockerNamespace, Name: "app " + app.Slug})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// orgConvertSubjectsLocked lists the projects, then the live standalone
// apps, of an organization.
func (m *MemStore) orgConvertSubjectsLocked(orgID string) []convertSubject {
	var projects, apps []convertSubject
	for _, p := range m.projects {
		if p.OrgID == orgID {
			projects = append(projects, convertSubject{kind: OrgResourceMoveProject, id: p.ID, name: p.Slug})
		}
	}
	for _, app := range m.apps {
		m.ensureAppOrgLocked(&app)
		if app.OrgID == orgID && app.ProjectID == "" && app.Status != AppDeleted {
			apps = append(apps, convertSubject{kind: OrgResourceMoveApp, id: app.ID, name: app.Slug})
		}
	}
	byName := func(a, b convertSubject) int {
		if a.name != b.name {
			return compareStrings(a.name, b.name)
		}
		return compareStrings(a.id, b.id)
	}
	slices.SortFunc(projects, byName)
	slices.SortFunc(apps, byName)
	return append(projects, apps...)
}

// snapshotOrgConvertLocked copies every map a conversion writes and returns
// the function that puts them back.
func (m *MemStore) snapshotOrgConvertLocked() func() {
	apps, projects, buckets := maps.Clone(m.apps), maps.Clone(m.projects), maps.Clone(m.objectBuckets)
	queues, freezes := maps.Clone(m.queueBindings), maps.Clone(m.releaseFreezes)
	keys, invitations := maps.Clone(m.keys), maps.Clone(m.invitations)
	moves := slices.Clone(m.orgResourceMoves)
	return func() {
		m.apps, m.projects, m.objectBuckets = apps, projects, buckets
		m.queueBindings, m.releaseFreezes = queues, freezes
		m.keys, m.invitations = keys, invitations
		m.orgResourceMoves = moves
	}
}
