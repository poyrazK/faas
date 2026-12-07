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

// SecretGroupAppScope is the scope an app link stores and matches. An app has
// one production lane whether its deployments say default or production, so
// the production aliases fold into DefaultEnvScope.
func SecretGroupAppScope(scope string) string {
	if IsProductionScope(scope) {
		return DefaultEnvScope
	}
	return scope
}

// canonical folds an app link's production alias into DefaultEnvScope.
func (t SecretGroupLinkTarget) canonical() SecretGroupLinkTarget {
	if t.Kind == SecretGroupTargetApp {
		t.Scope = SecretGroupAppScope(t.Scope)
	}
	return t
}

// secretGroupAppLinkReaches reports whether an app link's scope reaches a
// deployment scope.
func secretGroupAppLinkReaches(linkScope, deploymentScope string) bool {
	return SecretGroupAppScope(linkScope) == SecretGroupAppScope(deploymentScope)
}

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
	// OverriddenKeys are the group's keys the app scope sets itself; its
	// own value wins there (prod hunt r106).
	OverriddenKeys []string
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
	latest := m.secretGroupLatestChangeLocked(group.ID)
	if group.UpdatedAt.After(latest) {
		// Every value write advances it, so an unset still counts after
		// its retained version is purged.
		latest = group.UpdatedAt
	}
	type appScope struct{ app, scope string }
	// reached maps each app scope to when what it should hold last changed:
	// the group's latest change or the newest link that reaches it.
	reached := map[appScope]time.Time{}
	reach := func(target appScope, linked time.Time) {
		changed := latest
		if linked.After(changed) {
			changed = linked
		}
		if prev, ok := reached[target]; !ok || changed.After(prev) {
			reached[target] = changed
		}
	}
	for _, link := range m.secretGroupLinksSortedLocked() {
		if link.GroupID != group.ID {
			continue
		}
		if link.Target.Kind == SecretGroupTargetApp {
			reach(appScope{link.Target.AppID, link.Target.Scope}, link.CreatedAt)
			if link.Target.Scope == DefaultEnvScope {
				reach(appScope{link.Target.AppID, "production"}, link.CreatedAt)
			}
			continue
		}
		for _, app := range m.apps {
			if app.AccountID != link.AccountID || app.ProjectID != link.Target.ProjectID || !inheritsProjectEnvironment(app) ||
				app.Status == "deleted" {
				continue
			}
			reach(appScope{app.ID, link.Target.EnvironmentSlug}, link.CreatedAt)
			if link.Target.EnvironmentSlug == "production" {
				reach(appScope{app.ID, DefaultEnvScope}, link.CreatedAt)
			}
		}
	}
	out := []SecretGroupReach{}
	for target, changed := range reached {
		row := SecretGroupReach{AppID: target.app, AppSlug: m.apps[target.app].Slug, Scope: target.scope, OverriddenKeys: []string{}}
		for _, value := range m.secretGroupValues {
			if value.GroupID != group.ID {
				continue
			}
			scopes := []string{target.scope}
			if target.scope == DefaultEnvScope || target.scope == "production" {
				// default and production are one environment.
				scopes = []string{DefaultEnvScope, "production"}
			}
			for _, scope := range scopes {
				_, secret := m.secrets[secretKey{target.app, scope, value.Key}]
				_, env := m.envs[envKey{target.app, scope, value.Key}]
				if secret || env {
					row.OverriddenKeys = append(row.OverriddenKeys, value.Key)
					break
				}
			}
		}
		sort.Strings(row.OverriddenKeys)
		for _, inst := range m.instances {
			d, ok := m.deployments[inst.DeploymentID]
			if !ok || inst.AppID != target.app || normalizedScope(d.Scope) != target.scope || !secretGroupHoldingStates[inst.State] {
				continue
			}
			row.Booted++
			if inst.StartedAt.Before(changed) {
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

// secretGroupLatestChangeLocked is when a group's values last changed: a
// value set, or a key unset (its retained 'delete' version).
func (m *MemStore) secretGroupLatestChangeLocked(groupID string) time.Time {
	var latest time.Time
	for _, value := range m.secretGroupValuesLocked(groupID) {
		if value.UpdatedAt.After(latest) {
			latest = value.UpdatedAt
		}
	}
	for k, list := range m.secretGroupVersions {
		for _, v := range list {
			if v.ReplacedBy == "delete" && v.ReplacedAt.After(latest) && k == secretGroupValueKey(groupID, v.Key) {
				latest = v.ReplacedAt
			}
		}
	}
	return latest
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
	app = app.canonical()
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
	link.Target = link.Target.canonical()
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
	for _, existing := range m.secretGroupLinksSortedLocked() {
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
	m.secretGroupLinkChangedLocked(link, true)
	return m.decorateSecretGroupLinkLocked(link), true, nil
}

func (m *MemStore) UnlinkSecretGroup(_ context.Context, accountID, name string, target SecretGroupLinkTarget) error {
	target = target.canonical()
	m.mu.Lock()
	defer m.mu.Unlock()
	group, ok := m.secretGroupByNameLocked(accountID, name)
	if !ok {
		return ErrNotFound
	}
	for id, link := range m.secretGroupLinks {
		if link.GroupID == group.ID && link.Target.same(target) {
			delete(m.secretGroupLinks, id)
			m.secretGroupLinkChangedLocked(link, true)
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
// those whose app is deleted, as the PostgreSQL reads do. A deleted
// environment's links are removed with it (deleteProjectEnvironmentSecretsLocked),
// as the environment trigger does.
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
		return ok && app.AccountID == accountID && app.Status != "deleted"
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

// secretGroupLinkedToLocked reports whether group is linked to target.
func (m *MemStore) secretGroupLinkedToLocked(groupID string, target SecretGroupLinkTarget) bool {
	for _, link := range m.secretGroupLinksSortedLocked() {
		if link.GroupID == groupID && link.Target.same(target) {
			return true
		}
	}
	return false
}

// secretGroupConflictsAtLocked reports whether linking group to target would
// give target a key another linked group already gives, as LinkSecretGroup
// refuses; it mirrors SecretGroupLinkConflict.
func (m *MemStore) secretGroupConflictsAtLocked(groupID string, target SecretGroupLinkTarget) bool {
	for _, value := range m.secretGroupValuesLocked(groupID) {
		if m.secretGroupKeyProviderLocked(groupID, target, value.Key) != "" {
			return true
		}
	}
	return false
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

// secretGroupLinkChangedLocked mirrors secret_group_link_stamp's advance of
// an environment's shared secret generation: what the environment inherits
// changed, so qualification evidence against the old set no longer holds.
func (m *MemStore) secretGroupLinkChangedLocked(link SecretGroupLink, presenceChanged bool) {
	if presenceChanged {
		if m.secretGroupPresenceChangedAt == nil {
			m.secretGroupPresenceChangedAt = make(map[SecretGroupLinkTarget]time.Time)
		}
		m.secretGroupPresenceChangedAt[link.Target] = time.Now().UTC()
	}
	if link.Target.Kind == SecretGroupTargetEnvironment {
		m.advanceProjectSharedSecretGenerationLocked(link.Target.ProjectID, link.Target.EnvironmentSlug)
	}
}

// secretGroupValuesChangedLocked stamps every link of a group whose values
// changed.
func (m *MemStore) secretGroupValuesChangedLocked(groupID string, presenceChanged bool) {
	for _, link := range m.secretGroupLinksSortedLocked() {
		if link.GroupID == groupID {
			m.secretGroupLinkChangedLocked(link, presenceChanged)
		}
	}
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
