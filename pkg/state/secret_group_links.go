// adr: 20261130214124
package state

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"
)

// ErrSecretGroupLinkLimit is returned when a new link would exceed
// SecretGroupLinkCountMax for one group.
var ErrSecretGroupLinkLimit = errors.New("state: secret group link limit reached")

// ErrSecretGroupLinked is returned when deleting a group that still has links.
var ErrSecretGroupLinked = errors.New("state: secret group is linked")

// ErrSecretGroupKeyConflict matches every *SecretGroupKeyConflict.
var ErrSecretGroupKeyConflict = errors.New("state: secret group key conflict")

// SecretGroupKeyConflict reports that two groups linked to one target would
// both provide Key (ADR-20261130214124 §4): within a layer no group outranks
// another, so the link or the new key is refused.
type SecretGroupKeyConflict struct{ Key, OtherGroup string }

func (e *SecretGroupKeyConflict) Error() string {
	return fmt.Sprintf("state: secret group %q also provides %s to this target", e.OtherGroup, e.Key)
}

func (e *SecretGroupKeyConflict) Is(target error) bool { return target == ErrSecretGroupKeyConflict }

// SecretGroupLinkTarget is where a group's values reach: every service of a
// project environment, or one app in one deployment scope.
type SecretGroupLinkTarget struct {
	Kind                       string
	ProjectID, EnvironmentSlug string
	AppID, Scope               string
}

func (t SecretGroupLinkTarget) valid() bool {
	switch t.Kind {
	case SecretGroupTargetEnvironment:
		return t.ProjectID != "" && secretGroupEnvironmentPattern.MatchString(t.EnvironmentSlug) && t.AppID == "" && t.Scope == ""
	case SecretGroupTargetApp:
		return t.AppID != "" && secretGroupNamePattern.MatchString(t.Scope) && t.ProjectID == "" && t.EnvironmentSlug == ""
	}
	return false
}

func (t SecretGroupLinkTarget) same(o SecretGroupLinkTarget) bool { return t == o }

var secretGroupEnvironmentPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,31}[a-z0-9])?$`)

// SecretGroupLink is one link of a group. ProjectSlug and AppSlug are filled
// on reads.
type SecretGroupLink struct {
	ID, GroupID, AccountID string
	Target                 SecretGroupLinkTarget
	ProjectSlug, AppSlug   string
	CreatedBy              string
	CreatedAt              time.Time
}

// SecretGroupLinkStore links groups to targets in the group's namespace. A
// target outside the namespace, or across the owner rule (a personal group
// reaches only personal resources, an organization's group only that
// organization's), is ErrNotFound. Linking an existing link returns it with
// created false. A link that would give a target one key from two groups is a
// *SecretGroupKeyConflict; a link over max is ErrSecretGroupLinkLimit.
type SecretGroupLinkStore interface {
	LinkSecretGroup(ctx context.Context, name string, link SecretGroupLink, max int) (SecretGroupLink, bool, error)
	UnlinkSecretGroup(ctx context.Context, accountID, name string, target SecretGroupLinkTarget) error
	ListSecretGroupLinks(ctx context.Context, accountID, name string) ([]SecretGroupLink, error)
	// LinkedSecretGroupValues lists, without ciphertext, the values of the
	// groups linked to an environment target and an app target (either may be
	// the zero target), before precedence: environment links first, then app
	// links, each by key and group.
	LinkedSecretGroupValues(ctx context.Context, accountID string, environment, app SecretGroupLinkTarget) ([]LinkedSecretGroupValue, error)
	// SecretGroupReach lists the app scopes the group reaches, by app slug
	// and scope, with their booted instances and how many of those booted
	// before the group's latest value change. A missing group is ErrNotFound.
	SecretGroupReach(ctx context.Context, accountID, name string) ([]SecretGroupReach, error)
}

// SecretGroupReach is one app scope a group reaches. Stale instances booted
// before the group's latest value change and hold an older value until they
// boot again.
type SecretGroupReach struct {
	AppID, AppSlug, Scope string
	Booted, Stale         int
}

// secretGroupHoldingStates are the instance states whose guest has read its
// environment and keeps it until it boots again.
var secretGroupHoldingStates = map[string]bool{instanceStateRunning: true, "warm": true, "frozen": true}

func (m *MemStore) SecretGroupReach(_ context.Context, accountID, name string) ([]SecretGroupReach, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(accountID, name)
	if !ok {
		return nil, ErrNotFound
	}
	var latest time.Time
	for _, value := range m.secretGroupValuesLocked(group.ID) {
		if value.UpdatedAt.After(latest) {
			latest = value.UpdatedAt
		}
	}
	type appScope struct{ app, scope string }
	reached := map[appScope]bool{}
	for _, link := range m.secretGroupLinksSortedLocked() {
		if link.GroupID != group.ID {
			continue
		}
		if link.Target.Kind == SecretGroupTargetApp {
			reached[appScope{link.Target.AppID, link.Target.Scope}] = true
			continue
		}
		for _, app := range m.apps {
			if app.AccountID != link.AccountID || app.ProjectID != link.Target.ProjectID || !inheritsProjectEnvironment(app) {
				continue
			}
			reached[appScope{app.ID, link.Target.EnvironmentSlug}] = true
			if link.Target.EnvironmentSlug == "production" {
				reached[appScope{app.ID, DefaultEnvScope}] = true
			}
		}
	}
	out := []SecretGroupReach{}
	for target := range reached {
		row := SecretGroupReach{AppID: target.app, AppSlug: m.apps[target.app].Slug, Scope: target.scope}
		for _, inst := range m.instances {
			d, ok := m.deployments[inst.DeploymentID]
			if !ok || inst.AppID != target.app || normalizedScope(d.Scope) != target.scope || !secretGroupHoldingStates[inst.State] {
				continue
			}
			row.Booted++
			if inst.StartedAt.Before(latest) {
				row.Stale++
			}
		}
		if row.Booted > 0 || target.scope != "production" {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AppSlug != out[j].AppSlug {
			return out[i].AppSlug < out[j].AppSlug
		}
		return out[i].Scope < out[j].Scope
	})
	return out, nil
}

func normalizedScope(scope string) string {
	if scope == "" {
		return DefaultEnvScope
	}
	return scope
}

// LinkedSecretGroupValue is one group value that reaches an app's scope.
type LinkedSecretGroupValue struct {
	Layer, Group, Key string
	SecretVersion     int64
	ValueHash         string
}

func (m *MemStore) LinkedSecretGroupValues(_ context.Context, accountID string, environment, app SecretGroupLinkTarget) ([]LinkedSecretGroupValue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []LinkedSecretGroupValue{}
	for _, link := range m.secretGroupLinksSortedLocked() {
		group, ok := m.secretGroups[link.GroupID]
		if link.AccountID != accountID || !ok || (link.Target != environment && link.Target != app) {
			continue
		}
		for _, value := range m.secretGroupValuesLocked(group.ID) {
			out = append(out, LinkedSecretGroupValue{Layer: link.Target.Kind, Group: group.Name, Key: value.Key,
				SecretVersion: value.SecretVersion, ValueHash: value.ValueHash})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Layer != b.Layer {
			return a.Layer < b.Layer
		}
		if a.Key != b.Key {
			return a.Key < b.Key
		}
		return a.Group < b.Group
	})
	return out, nil
}

var _ SecretGroupLinkStore = (*MemStore)(nil)

func (m *MemStore) LinkSecretGroup(_ context.Context, name string, link SecretGroupLink, max int) (SecretGroupLink, bool, error) {
	if link.AccountID == "" || !link.Target.valid() || max < 1 {
		return SecretGroupLink{}, false, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(link.AccountID, name)
	if !ok || !m.secretGroupTargetAllowedLocked(link.AccountID, link.Target) {
		return SecretGroupLink{}, false, ErrNotFound
	}
	count := 0
	for _, existing := range m.secretGroupLinks {
		if existing.GroupID != group.ID {
			continue
		}
		if existing.Target.same(link.Target) {
			return m.decorateSecretGroupLinkLocked(existing), false, nil
		}
		count++
	}
	if count >= max {
		return SecretGroupLink{}, false, ErrSecretGroupLinkLimit
	}
	for _, value := range m.secretGroupValuesLocked(group.ID) {
		if other := m.secretGroupKeyProviderLocked(group.ID, link.Target, value.Key); other != "" {
			return SecretGroupLink{}, false, &SecretGroupKeyConflict{Key: value.Key, OtherGroup: other}
		}
	}
	if m.secretGroupLinks == nil {
		m.secretGroupLinks = map[string]SecretGroupLink{}
	}
	link.ID, link.GroupID, link.CreatedAt = newID(), group.ID, time.Now().UTC()
	link.ProjectSlug, link.AppSlug = "", ""
	m.secretGroupLinks[link.ID] = link
	return m.decorateSecretGroupLinkLocked(link), true, nil
}

func (m *MemStore) UnlinkSecretGroup(_ context.Context, accountID, name string, target SecretGroupLinkTarget) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(accountID, name)
	if !ok {
		return ErrNotFound
	}
	for id, link := range m.secretGroupLinks {
		if link.GroupID == group.ID && link.Target.same(target) {
			delete(m.secretGroupLinks, id)
			return nil
		}
	}
	return ErrNotFound
}

func (m *MemStore) ListSecretGroupLinks(_ context.Context, accountID, name string) ([]SecretGroupLink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(accountID, name)
	if !ok {
		return nil, ErrNotFound
	}
	out := []SecretGroupLink{}
	for _, link := range m.secretGroupLinksSortedLocked() {
		if link.GroupID == group.ID {
			out = append(out, m.decorateSecretGroupLinkLocked(link))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Target.Kind != b.Target.Kind {
			return a.Target.Kind < b.Target.Kind
		}
		if a.ProjectSlug+"\x00"+a.Target.EnvironmentSlug != b.ProjectSlug+"\x00"+b.Target.EnvironmentSlug {
			return a.ProjectSlug+"\x00"+a.Target.EnvironmentSlug < b.ProjectSlug+"\x00"+b.Target.EnvironmentSlug
		}
		return a.AppSlug+"\x00"+a.Target.Scope < b.AppSlug+"\x00"+b.Target.Scope
	})
	return out, nil
}

// secretGroupLinksSortedLocked returns the live links ordered by ID, dropping
// those whose target is gone, as the foreign keys and the environment trigger
// do in PostgreSQL.
func (m *MemStore) secretGroupLinksSortedLocked() []SecretGroupLink {
	out := make([]SecretGroupLink, 0, len(m.secretGroupLinks))
	for _, link := range m.secretGroupLinks {
		if m.secretGroupTargetLiveLocked(link.AccountID, link.Target) {
			out = append(out, link)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *MemStore) secretGroupTargetLiveLocked(accountID string, target SecretGroupLinkTarget) bool {
	switch target.Kind {
	case SecretGroupTargetEnvironment:
		for _, env := range m.projectEnvironments {
			if env.ProjectID == target.ProjectID && env.Slug == target.EnvironmentSlug && env.AccountID == accountID {
				return true
			}
		}
	case SecretGroupTargetApp:
		app, ok := m.apps[target.AppID]
		return ok && app.AccountID == accountID
	}
	return false
}

// secretGroupTargetAllowedLocked applies the namespace and owner rule: an
// organization's group reaches only resources that organization owns; a
// personal group only resources with no organization or a personal one.
func (m *MemStore) secretGroupTargetAllowedLocked(accountID string, target SecretGroupLinkTarget) bool {
	if !m.secretGroupTargetLiveLocked(accountID, target) {
		return false
	}
	orgID := ""
	if target.Kind == SecretGroupTargetApp {
		orgID = m.apps[target.AppID].OrgID
	} else {
		project, ok := m.projects[target.ProjectID]
		if !ok || project.AccountID != accountID {
			return false
		}
		orgID = project.OrgID
	}
	if owner, ok := m.orgs[accountID]; ok && !owner.Personal {
		return orgID == accountID
	}
	if orgID == "" {
		return true
	}
	org, ok := m.orgs[orgID]
	return ok && org.Personal
}

// secretGroupKeyProviderLocked names another group linked to target that
// provides key, or "".
func (m *MemStore) secretGroupKeyProviderLocked(groupID string, target SecretGroupLinkTarget, key string) string {
	others := []string{}
	for _, link := range m.secretGroupLinksSortedLocked() {
		if link.GroupID == groupID || !link.Target.same(target) {
			continue
		}
		if _, ok := m.secretGroupValues[secretGroupValueKey(link.GroupID, key)]; ok {
			others = append(others, m.secretGroups[link.GroupID].Name)
		}
	}
	if len(others) == 0 {
		return ""
	}
	sort.Strings(others)
	return others[0]
}

// secretGroupKeyConflictLocked reports a new key of group that another group
// already gives one of group's targets.
func (m *MemStore) secretGroupKeyConflictLocked(groupID, key string) error {
	others := []string{}
	for _, link := range m.secretGroupLinksSortedLocked() {
		if link.GroupID != groupID {
			continue
		}
		if other := m.secretGroupKeyProviderLocked(groupID, link.Target, key); other != "" {
			others = append(others, other)
		}
	}
	if len(others) == 0 {
		return nil
	}
	sort.Strings(others)
	return &SecretGroupKeyConflict{Key: key, OtherGroup: others[0]}
}

func (m *MemStore) secretGroupLinkedLocked(groupID string) bool {
	for _, link := range m.secretGroupLinksSortedLocked() {
		if link.GroupID == groupID {
			return true
		}
	}
	return false
}

func (m *MemStore) decorateSecretGroupLinkLocked(link SecretGroupLink) SecretGroupLink {
	if link.Target.Kind == SecretGroupTargetEnvironment {
		link.ProjectSlug = m.projects[link.Target.ProjectID].Slug
	} else {
		link.AppSlug = m.apps[link.Target.AppID].Slug
	}
	return link
}
