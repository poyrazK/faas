package state

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AppRollbackTargetStore keeps health observations independent of manual holds.
// Only internal production observers can record health.
type AppRollbackTargetStore interface {
	AppRollbackTargets(context.Context, string, string, string) (api.AppRollbackTargets, error)
	AppRollbackTargetsPage(context.Context, string, string, string, int, *string) (api.AppRollbackTargets, error)
	AppRollbackUndoTarget(context.Context, string, string, string) (api.AppRollbackTarget, error)
	AppRollbackArtifacts(context.Context, string, string, string) ([]ProjectRollbackProtectionArtifact, error)
	ProtectAppRollback(context.Context, string, string, string, int, []ProjectRollbackProtectionArtifact) (api.AppRollbackProtection, error)
	RecordAppRollbackHealth(context.Context, string, string, string, string, bool, time.Time) error
}

const appRollbackTargetPageSize = 10

const autoRollbackWindow = time.Duration(api.AppRollbackProtectionMaxSeconds) * time.Second

type appRollbackRecord struct {
	api.AppRollbackTarget
	keys []string
}

func (p appRollbackRecord) protected(now time.Time) bool {
	return p.UndoUntil != nil && p.UndoUntil.After(now) || p.ManualUntil != nil && p.ManualUntil.After(now) || p.AutomaticUntil != nil && p.AutomaticUntil.After(now)
}

func (m *MemStore) appRollbackProtectsArtifactLocked(key string) bool {
	now := time.Now()
	for _, p := range m.appRollbackProtections {
		if p.protected(now) && slices.Contains(p.keys, key) {
			return true
		}
	}
	return false
}

// The list includes older pinned releases even if failed builds have filled
// the recent history. Pick by observation time before checking readiness.
// A missing layer or release guard must never cause an implicit fallback.
func summarizeAppTargets(app, current string, rows []api.AppRollbackTarget, now time.Time) api.AppRollbackTargets {
	out := api.AppRollbackTargets{AppID: app, CurrentDeploymentID: current, Targets: []api.AppRollbackTarget{}}
	var latest time.Time
	for _, t := range rows {
		if t.DeploymentID == current {
			out.CurrentRevision = t.Revision
			continue
		}
		if t.Health == "" {
			t.Health = "unknown"
		}
		if t.UndoUntil != nil && !t.UndoUntil.After(now) {
			t.UndoUntil = nil
		}
		if t.ManualUntil != nil && !t.ManualUntil.After(now) {
			t.ManualUntil = nil
		}
		if t.AutomaticUntil != nil && !t.AutomaticUntil.After(now) {
			t.AutomaticUntil = nil
		}
		if t.Health == "healthy" {
			if t.AutomaticUntil == nil || t.ObservedAt == nil || t.ObservedAt.After(now) {
				t.Health = "stale"
			} else if t.ObservedAt.After(latest) || t.ObservedAt.Equal(latest) && t.DeploymentID > out.LastHealthyDeploymentID {
				latest = *t.ObservedAt
				out.LastHealthyDeploymentID = t.DeploymentID
			}
		}
		out.Targets = append(out.Targets, t)
	}
	return out
}

// Include a last-healthy candidate on the first page even when its revision
// is older than the page. An opaque cursor carries that original pin,
// including an empty pin. Numeric paging uses the current last-healthy release.
func paginateAppTargets(out api.AppRollbackTargets, before int, cursorPin *string) api.AppRollbackTargets {
	pinned := out.LastHealthyDeploymentID
	if cursorPin != nil {
		pinned = *cursorPin
	}
	page := make([]api.AppRollbackTarget, 0, appRollbackTargetPageSize)
	if before == 0 && pinned != "" {
		for _, target := range out.Targets {
			if target.DeploymentID == pinned {
				page = append(page, target)
				break
			}
		}
	}
	for _, target := range out.Targets {
		if target.DeploymentID == pinned || before != 0 && target.Revision >= before {
			continue
		}
		if len(page) == appRollbackTargetPageSize {
			out.NextBeforeRevision = page[len(page)-1].Revision
			out.NextCursor = strconv.Itoa(out.NextBeforeRevision) + ":" + pinned
			break
		}
		page = append(page, target)
	}
	slices.SortFunc(page, func(a, b api.AppRollbackTarget) int { return b.Revision - a.Revision })
	out.Targets = page
	return out
}

func readAppTargets(ctx context.Context, db sqlc.DBTX, account, app, current string, before int, cursorPin *string) (api.AppRollbackTargets, error) {
	rows, err := db.Query(ctx, `
 with recent as (
  select d.id from deployments d where d.app_id=$2 and d.scope='default' and d.deleted_at is null
    and d.status in ('live','superseded') order by d.revision desc limit 11
 ), last_healthy as (
  select d.id from app_rollback_protections p join deployments d on d.id=p.deployment_id
  where p.app_id=$2 and d.app_id=$2 and d.scope='default' and d.id<>$3
    and p.health='healthy' and p.automatic_until>statement_timestamp() and p.observed_at<=statement_timestamp()
    and (p.observed_at<greatest(d.promoted_at,d.rollout_completed_at)) is not true
  order by p.observed_at desc,d.id desc limit 1
 ), pin as (
  select case when $6::text is null then (select id from last_healthy) else nullif($6,'')::uuid end as id
 ), page as (
  select d.id from deployments d
  where d.app_id=$2 and d.scope='default' and d.id<>$3
    and d.id is distinct from (select id from pin)
    and ($4::int=0 or d.revision<$4)
    and (d.id in (select id from recent) or exists (
      select 1 from app_rollback_protections p where p.deployment_id=d.id and p.app_id=$2
        and greatest(p.automatic_until,p.manual_until,p.undo_until)>statement_timestamp()
    ))
  order by d.revision desc,d.id desc limit $5
 ), selected as (
  select id from page union select $3::uuid union select id from last_healthy
 )
 select d.id::text,d.revision,
    case when p.observed_at < greatest(d.promoted_at,d.rollout_completed_at) then 'stale' else coalesce(p.health,'unknown') end,
    p.observed_at,coalesce(p.source,''),p.automatic_until,p.manual_until,p.undo_until,coalesce(p.layer_bytes,0),
    coalesce(d.id in (select id from page) or $4=0 and d.id=(select id from pin),false)
 from selected c join deployments d on d.id=c.id join apps a on a.id=d.app_id
 left join app_rollback_protections p on p.deployment_id=d.id and p.app_id=a.id
 where a.account_id=$1 and a.id=$2 and a.status<>'deleted' and d.scope='default'
 order by d.revision desc,d.id desc`, account, app, current, before, appRollbackTargetPageSize+1, cursorPin)
	if err != nil {
		return api.AppRollbackTargets{}, err
	}
	defer rows.Close()
	var list []api.AppRollbackTarget
	candidates := make(map[string]bool)
	for rows.Next() {
		var t api.AppRollbackTarget
		var candidate bool
		if err := rows.Scan(&t.DeploymentID, &t.Revision, &t.Health, &t.ObservedAt, &t.Source, &t.AutomaticUntil, &t.ManualUntil, &t.UndoUntil, &t.LayerBytes, &candidate); err != nil {
			return api.AppRollbackTargets{}, err
		}
		list = append(list, t)
		candidates[t.DeploymentID] = candidate
	}
	out := summarizeAppTargets(app, current, list, time.Now().UTC())
	out.Targets = slices.DeleteFunc(out.Targets, func(target api.AppRollbackTarget) bool {
		return !candidates[target.DeploymentID]
	})
	return out, rows.Err()
}

func (s *PgStore) AppRollbackTargets(ctx context.Context, account, app, current string) (api.AppRollbackTargets, error) {
	return s.AppRollbackTargetsPage(ctx, account, app, current, 0, nil)
}

func (s *PgStore) AppRollbackTargetsPage(ctx context.Context, account, app, current string, before int, cursorPin *string) (api.AppRollbackTargets, error) {
	out, err := readAppTargets(ctx, s.pool, account, app, current, before, cursorPin)
	return paginateAppTargets(out, before, cursorPin), err
}

func (m *MemStore) appRollbackTargetsLocked(account, app, current string) (api.AppRollbackTargets, error) {
	a, ok := m.apps[app]
	if !ok || a.AccountID != account || a.Status == AppDeleted {
		return api.AppRollbackTargets{}, ErrNotFound
	}
	var list []api.AppRollbackTarget
	now := time.Now().UTC()
	for _, d := range m.deployments {
		if d.AppID != app || normalizedDeploymentScope(d.Scope) != DefaultEnvScope {
			continue
		}
		p := m.appRollbackProtections[d.ID]
		if d.ID != current && !p.protected(now) && (d.DeletedAt != nil || d.Status != DeployLive && d.Status != DeploySuperseded) {
			continue
		}
		t := p.AppRollbackTarget
		if t.ObservedAt != nil && (d.PromotedAt != nil && t.ObservedAt.Before(d.PromotedAt.Truncate(time.Microsecond)) || d.RolloutCompletedAt != nil && t.ObservedAt.Before(d.RolloutCompletedAt.Truncate(time.Microsecond))) {
			t.Health = "stale"
		}
		t.DeploymentID, t.Revision = d.ID, d.Revision
		list = append(list, t)
	}
	slices.SortFunc(list, func(a, b api.AppRollbackTarget) int { return b.Revision - a.Revision })
	if len(list) > 11 {
		list = append(list[:11], slices.DeleteFunc(list[11:], func(t api.AppRollbackTarget) bool {
			return t.DeploymentID != current && !m.appRollbackProtections[t.DeploymentID].protected(now)
		})...)
	}
	return summarizeAppTargets(app, current, list, now), nil
}

func (m *MemStore) AppRollbackTargets(ctx context.Context, account, app, current string) (api.AppRollbackTargets, error) {
	return m.AppRollbackTargetsPage(ctx, account, app, current, 0, nil)
}

func (m *MemStore) AppRollbackTargetsPage(_ context.Context, account, app, current string, before int, cursorPin *string) (api.AppRollbackTargets, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out, err := m.appRollbackTargetsLocked(account, app, current)
	return paginateAppTargets(out, before, cursorPin), err
}

// Read the exact displaced release independently of the target list cursor.
func (s *PgStore) AppRollbackUndoTarget(ctx context.Context, account, app, dep string) (api.AppRollbackTarget, error) {
	t := api.AppRollbackTarget{AppRollbackProtection: api.AppRollbackProtection{DeploymentID: dep}}
	err := s.pool.QueryRow(ctx, `
 select d.revision,p.undo_until from deployments d join apps a on a.id=d.app_id
 left join app_rollback_protections p on p.deployment_id=d.id and p.app_id=a.id
 where a.account_id=$1 and a.id=$2 and a.status<>'deleted' and d.id=$3 and d.scope='default'`, account, app, dep).Scan(&t.Revision, &t.UndoUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}

func (m *MemStore) AppRollbackUndoTarget(_ context.Context, account, app, dep string) (api.AppRollbackTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, d := m.apps[app], m.deployments[dep]
	if a.AccountID != account || a.Status == AppDeleted || d.AppID != app || normalizedDeploymentScope(d.Scope) != DefaultEnvScope {
		return api.AppRollbackTarget{}, ErrNotFound
	}
	t := m.appRollbackProtections[dep].AppRollbackTarget
	t.DeploymentID, t.Revision = d.ID, d.Revision
	return t, nil
}

func readAppArtifacts(ctx context.Context, db sqlc.DBTX, account, app, dep string) ([]ProjectRollbackProtectionArtifact, error) {
	rows, err := db.Query(ctx, `
 with target as (
  select d.id,a.slug,d.rootfs_key,coalesce(d.rootfs_bytes,0) as bytes,p.storage_keys,p.layer_bytes
  from apps a join deployments d on d.app_id=a.id
  left join app_rollback_protections p on p.deployment_id=d.id and greatest(p.manual_until,p.automatic_until,p.undo_until)>clock_timestamp()
  where a.account_id=$1 and a.id=$2 and a.status<>'deleted' and d.id=$3 and d.scope='default' and (`+projectRollbackRestorableSQL+`)
 )
 select slug,rootfs_key,bytes,storage_keys,coalesce(layer_bytes,0) from target union all
 select t.slug,l.storage_key,l.bytes,t.storage_keys,coalesce(t.layer_bytes,0) from target t join deployment_sidecar_layers l on l.deployment_id=t.id`, account, app, dep)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var artifacts []ProjectRollbackProtectionArtifact
	var held appRollbackRecord
	for rows.Next() {
		a := ProjectRollbackProtectionArtifact{AppID: app, DeploymentID: dep}
		if err := rows.Scan(&a.Service, &a.Key, &a.Bytes, &held.keys, &held.LayerBytes); err != nil {
			return nil, err
		}
		artifacts = append(artifacts, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return validateAppRollbackArtifacts(artifacts, held)
}

// Do not transfer a live protection or production proof to replacement layers.
func validateAppRollbackArtifacts(artifacts []ProjectRollbackProtectionArtifact, held appRollbackRecord) ([]ProjectRollbackProtectionArtifact, error) {
	artifacts, err := validateProjectRollbackProtectionArtifacts(artifacts)
	if err != nil || len(held.keys) == 0 {
		return artifacts, err
	}
	_, keys, size, err := projectRollbackProtectionAssets(artifacts)
	if err != nil || size != held.LayerBytes || !slices.Equal(held.keys, slices.Sorted(maps.Keys(keys))) {
		return nil, ErrConflict
	}
	return artifacts, nil
}

func (s *PgStore) AppRollbackArtifacts(ctx context.Context, account, app, dep string) ([]ProjectRollbackProtectionArtifact, error) {
	return readAppArtifacts(ctx, s.pool, account, app, dep)
}
func (m *MemStore) appRollbackArtifactsLocked(account, app, dep string) ([]ProjectRollbackProtectionArtifact, error) {
	a, d := m.apps[app], m.deployments[dep]
	if a.AccountID != account || a.Status == AppDeleted || d.AppID != app || normalizedDeploymentScope(d.Scope) != DefaultEnvScope || !m.projectRollbackRestorableLocked(d) {
		return nil, ErrNotFound
	}
	item := ProjectRollbackProtectionArtifact{AppID: app, DeploymentID: dep, Service: a.Slug, Key: d.RootfsKey, Bytes: d.RootfsBytes}
	artifacts := []ProjectRollbackProtectionArtifact{item}
	for _, l := range m.deploymentSidecarLayers {
		if l.DeploymentID == dep {
			item.Key, item.Bytes = l.StorageKey, l.Bytes
			artifacts = append(artifacts, item)
		}
	}
	held := m.appRollbackProtections[dep]
	if !held.protected(time.Now()) {
		held = appRollbackRecord{}
	}
	return validateAppRollbackArtifacts(artifacts, held)
}
func (m *MemStore) AppRollbackArtifacts(_ context.Context, account, app, dep string) ([]ProjectRollbackProtectionArtifact, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.appRollbackArtifactsLocked(account, app, dep)
}

func AppRollbackLayerBytes(artifacts []ProjectRollbackProtectionArtifact) (int64, error) {
	_, _, size, err := projectRollbackProtectionAssets(artifacts)
	return size, err
}

type appRollbackUpdate struct {
	seconds         int
	verified        []ProjectRollbackProtectionArtifact
	source          string
	healthy         bool
	at              time.Time
	allowSuperseded bool
}

func (u appRollbackUpdate) validate() error {
	if u.source == "" {
		if u.seconds < 1 || u.seconds > api.AppRollbackProtectionMaxSeconds || len(u.verified) == 0 {
			return ErrInvalidArgument
		}
	} else if u.at.IsZero() || u.at.After(time.Now()) || time.Since(u.at) >= autoRollbackWindow {
		return ErrInvalidArgument
	}
	return nil
}

func (u appRollbackUpdate) apply(p *appRollbackRecord, artifacts []ProjectRollbackProtectionArtifact, now time.Time) error {
	if u.source == "" {
		if !slices.Equal(artifacts, u.verified) {
			return ErrConflict
		}
		until := now.Add(time.Duration(u.seconds) * time.Second)
		if p.ManualUntil == nil || until.After(*p.ManualUntil) {
			p.ManualUntil = &until
		}
	} else {
		// A delayed success cannot overwrite an equal or newer failure.
		at := u.at.UTC().Truncate(time.Microsecond)
		if p.ObservedAt != nil && (at.Before(*p.ObservedAt) || at.Equal(*p.ObservedAt) && (u.healthy || p.Health == "failed")) {
			return errOldObservation
		}
		p.ObservedAt, p.Source = &at, u.source
		if !u.healthy {
			p.Health, p.AutomaticUntil = "failed", nil
			return nil
		}
		until := at.Add(autoRollbackWindow)
		p.Health, p.AutomaticUntil = "healthy", &until
	}
	_, keys, size, err := projectRollbackProtectionAssets(artifacts)
	if err != nil {
		return err
	}
	p.keys, p.LayerBytes = slices.Sorted(maps.Keys(keys)), size
	return nil
}

var errOldObservation = errors.New("rollback health observation already superseded")

func (s *PgStore) ProtectAppRollback(ctx context.Context, account, app, dep string, seconds int, verified []ProjectRollbackProtectionArtifact) (api.AppRollbackProtection, error) {
	return s.updateAppRollback(ctx, account, app, dep, appRollbackUpdate{seconds: seconds, verified: verified})
}
func (m *MemStore) ProtectAppRollback(ctx context.Context, account, app, dep string, seconds int, verified []ProjectRollbackProtectionArtifact) (api.AppRollbackProtection, error) {
	return m.updateAppRollback(ctx, account, app, dep, appRollbackUpdate{seconds: seconds, verified: verified})
}
func (s *PgStore) RecordAppRollbackHealth(ctx context.Context, account, app, dep, source string, healthy bool, at time.Time) error {
	_, err := s.updateAppRollback(ctx, account, app, dep, appRollbackUpdate{source: source, healthy: healthy, at: at})
	return err
}
func (m *MemStore) RecordAppRollbackHealth(ctx context.Context, account, app, dep, source string, healthy bool, at time.Time) error {
	_, err := m.updateAppRollback(ctx, account, app, dep, appRollbackUpdate{source: source, healthy: healthy, at: at})
	return err
}

func (s *PgStore) updateAppRollback(ctx context.Context, account, app, dep string, u appRollbackUpdate) (api.AppRollbackProtection, error) {
	var p appRollbackRecord
	p.DeploymentID = dep
	p.keys = []string{}
	if err := u.validate(); err != nil {
		return p.AppRollbackProtection, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return p.AppRollbackProtection, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := sqlc.New().LockCheckedRollbackApp(ctx, tx, sqlc.LockCheckedRollbackAppParams{AppID: mustPgUUID(app), AccountID: mustPgUUID(account)}); err != nil {
		return p.AppRollbackProtection, mapErr(err)
	}
	// Lock the deployment before reading its sidecars. This also fences writes
	// to the serving lane while attributing a production observation.
	var eligible bool
	var started *time.Time
	err = tx.QueryRow(ctx, `select (d.status='live' and d.traffic_percent=100 and d.rollout_state='complete'
 and (d.canary_total_steps=0 or d.canary_step>=d.canary_total_steps)
 and not exists (select 1 from deployments x where x.app_id=d.app_id and x.scope=d.scope and x.id<>d.id and x.status='live' and x.traffic_percent>0 and x.deleted_at is null))
 or ($3::boolean and d.status='superseded' and d.traffic_percent=0 and d.serving_ended_at>=$4 and (`+projectRollbackRestorableSQL+`)),
 greatest(d.promoted_at,d.rollout_completed_at) from deployments d
 where d.app_id=$1 and d.id=$2 and d.deleted_at is null and d.scope='default' for update`, app, dep, u.allowSuperseded, pgTimestamptzUTC(u.at)).Scan(&eligible, &started)
	if err != nil {
		return p.AppRollbackProtection, mapErr(err)
	}
	if u.source != "" && (!eligible || started != nil && u.at.Before(*started)) {
		return p.AppRollbackProtection, ErrCheckedRollbackChanged
	}
	err = tx.QueryRow(ctx, `select coalesce(p.health,'unknown'),p.observed_at,coalesce(p.source,''),p.automatic_until,p.manual_until,p.undo_until,coalesce(p.storage_keys,'{}'),coalesce(p.layer_bytes,0)
 from deployments d left join app_rollback_protections p on p.deployment_id=d.id where d.id=$1`, dep).Scan(&p.Health, &p.ObservedAt, &p.Source, &p.AutomaticUntil, &p.ManualUntil, &p.UndoUntil, &p.keys, &p.LayerBytes)
	if err != nil {
		return p.AppRollbackProtection, err
	}
	var artifacts []ProjectRollbackProtectionArtifact
	if u.source == "" || u.healthy {
		artifacts, err = readAppArtifacts(ctx, tx, account, app, dep)
		if err != nil {
			return p.AppRollbackProtection, err
		}
	}
	if err := u.apply(&p, artifacts, time.Now().UTC()); err != nil {
		if errors.Is(err, errOldObservation) {
			return p.AppRollbackProtection, nil
		}
		return p.AppRollbackProtection, err
	}
	if u.source == "" || u.healthy {
		for _, key := range p.keys {
			row, err := lockLayerArtifactTx(ctx, tx, key)
			if err != nil {
				return p.AppRollbackProtection, err
			}
			if row.State != LayerArtifactRetained {
				return p.AppRollbackProtection, ErrLayerArtifactRetired
			}
		}
	}
	_, err = tx.Exec(ctx, `insert into app_rollback_protections (deployment_id,app_id,health,observed_at,source,automatic_until,manual_until,storage_keys,layer_bytes)
 values ($1,$2,$3,$4,$5,$6,$7,$8,$9)
 on conflict (deployment_id) do update set health=excluded.health,observed_at=excluded.observed_at,source=excluded.source,
 automatic_until=excluded.automatic_until,manual_until=excluded.manual_until,storage_keys=excluded.storage_keys,layer_bytes=excluded.layer_bytes`,
		dep, app, p.Health, p.ObservedAt, p.Source, p.AutomaticUntil, p.ManualUntil, p.keys, p.LayerBytes)
	if err != nil {
		return p.AppRollbackProtection, err
	}
	if u.healthy {
		// Keep the verified live revision and its most recent verified predecessor.
		_, err = tx.Exec(ctx, `update app_rollback_protections set automatic_until=null where deployment_id in
    (select deployment_id from app_rollback_protections where app_id=$1 and automatic_until is not null order by observed_at desc,deployment_id desc offset 2)`, app)
		if err != nil {
			return p.AppRollbackProtection, err
		}
	}
	return p.AppRollbackProtection, tx.Commit(ctx)
}

func (m *MemStore) updateAppRollback(ctx context.Context, account, app, dep string, u appRollbackUpdate) (api.AppRollbackProtection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var zero api.AppRollbackProtection
	if err := u.validate(); err != nil {
		return zero, err
	}
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return zero, err
	}
	a, d := m.apps[app], m.deployments[dep]
	if a.AccountID != account || a.Status != AppActive && a.Status != AppEvictedCold || d.AppID != app || d.DeletedAt != nil || normalizedDeploymentScope(d.Scope) != DefaultEnvScope {
		return zero, ErrNotFound
	}
	if u.source != "" {
		if !m.projectRollbackRestorableLocked(d) || d.PromotedAt != nil && u.at.Before(*d.PromotedAt) || d.RolloutCompletedAt != nil && u.at.Before(*d.RolloutCompletedAt) {
			return zero, ErrCheckedRollbackChanged
		}
		superseded := u.allowSuperseded && d.Status == DeploySuperseded && d.TrafficPercent == 0 &&
			d.ServingEndedAt != nil && !u.at.After(*d.ServingEndedAt)
		if !superseded {
			if d.Status != DeployLive || d.TrafficPercent != 100 {
				return zero, ErrCheckedRollbackChanged
			}
			for _, x := range m.deployments {
				if x.ID != dep && x.AppID == app && normalizedDeploymentScope(x.Scope) == DefaultEnvScope && x.Status == DeployLive && x.TrafficPercent > 0 && x.DeletedAt == nil {
					return zero, ErrCheckedRollbackChanged
				}
			}
		}
	}
	var artifacts []ProjectRollbackProtectionArtifact
	if u.source == "" || u.healthy {
		var err error
		artifacts, err = m.appRollbackArtifactsLocked(account, app, dep)
		if err != nil {
			return zero, err
		}
	}
	p := m.appRollbackProtections[dep]
	p.DeploymentID = dep
	if err := u.apply(&p, artifacts, time.Now().UTC()); err != nil {
		if errors.Is(err, errOldObservation) {
			return p.AppRollbackProtection, nil
		}
		return zero, err
	}
	if u.source == "" || u.healthy {
		for _, key := range p.keys {
			if row, ok := m.layerArtifactRetention[key]; ok && row.State != LayerArtifactRetained {
				return zero, ErrLayerArtifactRetired
			}
		}
	}
	if m.appRollbackProtections == nil {
		m.appRollbackProtections = make(map[string]appRollbackRecord)
	}
	m.appRollbackProtections[dep] = p
	if u.healthy {
		var active []appRollbackRecord
		for id, other := range m.appRollbackProtections {
			if other.AutomaticUntil != nil && m.deployments[id].AppID == app {
				active = append(active, other)
			}
		}
		slices.SortFunc(active, func(a, b appRollbackRecord) int {
			if c := b.ObservedAt.Compare(*a.ObservedAt); c != 0 {
				return c
			}
			return strings.Compare(b.DeploymentID, a.DeploymentID)
		})
		for _, old := range active[min(2, len(active)):] {
			old.AutomaticUntil = nil
			m.appRollbackProtections[old.DeploymentID] = old
		}
	}
	return p.AppRollbackProtection, nil
}

type lastHealthyKey struct{}

// WithLastHealthyRollback binds the verified inventory to the final admission
// check under the same app lock used by observation and protection writers.
func WithLastHealthyRollback(ctx context.Context, verified []ProjectRollbackProtectionArtifact) context.Context {
	return context.WithValue(ctx, lastHealthyKey{}, slices.Clone(verified))
}
func checkLastHealthy(ctx context.Context, db sqlc.DBTX, account, app, target, current string) error {
	verified, ok := ctx.Value(lastHealthyKey{}).([]ProjectRollbackProtectionArtifact)
	if !ok {
		return nil
	}
	list, err := readAppTargets(ctx, db, account, app, current, 0, nil)
	if err != nil {
		return err
	}
	if list.LastHealthyDeploymentID != target {
		return ErrCheckedRollbackChanged
	}
	if _, err := db.Exec(ctx, "select id from deployments where id=$1 for share", target); err != nil {
		return err
	}
	actual, err := readAppArtifacts(ctx, db, account, app, target)
	if err != nil {
		return err
	}
	if !slices.Equal(verified, actual) {
		return ErrCheckedRollbackChanged
	}
	return nil
}
func (m *MemStore) checkLastHealthyLocked(ctx context.Context, account, app, target, current string) error {
	verified, ok := ctx.Value(lastHealthyKey{}).([]ProjectRollbackProtectionArtifact)
	if !ok {
		return nil
	}
	list, err := m.appRollbackTargetsLocked(account, app, current)
	if err != nil {
		return err
	}
	if list.LastHealthyDeploymentID != target {
		return ErrCheckedRollbackChanged
	}
	actual, err := m.appRollbackArtifactsLocked(account, app, target)
	if err != nil {
		return err
	}
	if !slices.Equal(verified, actual) {
		return ErrCheckedRollbackChanged
	}
	return nil
}
