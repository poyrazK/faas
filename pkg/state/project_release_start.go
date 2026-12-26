// adr: 20261223170000 — start a project's first production release.
package state

import (
	"context"
	"crypto/md5" //nolint:gosec // content comparison, not security; matches the query
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProjectReleaseStart is what serves a project's production from the default
// lane, and what stands between it and a first production release set.
type ProjectReleaseStart struct {
	// Hash covers the apps, their serving deployments, retention, and the
	// content of their default values. It carries no value.
	Hash string
	// ProductionHash covers the named production values, so a start replaces
	// only the ones its plan showed.
	ProductionHash  string
	ActiveReleaseID string
	Apps            []ProjectReleaseStartApp
}

type ProjectReleaseStartApp struct {
	AppID, Slug string
	// SourceDeploymentID is the one default-lane deployment with all the
	// traffic; empty when there is none or the traffic is split.
	SourceDeploymentID string
	RoutedDeployments  int
	// ProductionServing: the named production lane already takes traffic.
	ProductionServing bool
	RetentionSeconds  int
	// Variables and Secrets are the default keys to copy.
	Variables, Secrets []string
	// Changed names production values that differ from default, or that
	// default does not have. Production does not serve them today.
	ChangedVariables, ChangedSecrets []string
	// MissingValues counts default values production does not have yet.
	MissingValues int
	// ProductionOnlyVariables and ProductionOnlySecrets count the changed
	// keys default does not have; replacing removes them.
	ProductionOnlyVariables, ProductionOnlySecrets int
	// Postgres are the managed Postgres bindings of either lane. Each default
	// one gets a production binding to the same database before the switch.
	Postgres []ProjectReleaseStartPostgres
	// PostgresBindingCount is the app's bindings across every scope with the
	// ones the start adds, as the plan limit counts them.
	PostgresBindingCount int
	// Buckets are the bucket bindings of either lane. Each default one gets a
	// production key on the same bucket before the switch.
	Buckets []ProjectReleaseStartBucket
	// BucketClashes names the app's default buckets that cannot move to
	// production, because production has another bucket of that name.
	BucketClashes []string
	// BucketsCloning: an environment clone still reads the app's default
	// buckets, so they cannot move to production.
	BucketsCloning bool
	// Syncs are the secret syncs that write either lane. The start copies
	// their values as secrets and moves the default ones to production.
	Syncs []ProjectReleaseStartSync
	// Connections are other resources bound to the default lane that cannot
	// be moved yet (operations, mcp_readiness, ...).
	Connections []string
	// VariableCount and SecretCount are the app's totals after the copy,
	// across every scope, as plan limits count them.
	VariableCount, SecretCount int
}

// Why a Postgres binding stops a release start.
const (
	// ReleaseStartBindingAccess is a login the platform itself uses (the
	// Data API's, application Auth's).
	ReleaseStartBindingAccess   = "access"
	ReleaseStartBindingTimeouts = "timeouts"
	// ReleaseStartBindingNotReady is one being made, rotated, switched or deleted.
	ReleaseStartBindingNotReady = "not_ready"
	// ReleaseStartBindingDiffers is a production binding that no default
	// binding matches. Production does not use it today.
	ReleaseStartBindingDiffers = "production_differs"
)

type ProjectReleaseStartPostgres struct {
	// SourceID is the default binding; empty when only production has one.
	SourceID       string
	DatabaseID     string
	EnvironmentKey string
	Access         string
	// ProductionID is the production binding under the same key, if any.
	ProductionID string
	// Blocked is why the binding stops the start, or empty.
	Blocked string
}

type ProjectReleaseStartBucket struct {
	// SourceID is the default binding; empty when only production has one.
	SourceID   string
	BucketID   string
	BucketName string
	// Prefix starts the names of the binding's variables.
	Prefix string
	// ProductionID is the production binding under the same prefix, if any.
	ProductionID string
	// Blocked is ReleaseStartBindingNotReady, ReleaseStartBindingDiffers or empty.
	Blocked string
	// BucketKeys counts the bucket's active keys, whoever holds them.
	BucketKeys int
}

type ProjectReleaseStartSync struct {
	ID, Source string
	// Production: the sync already writes the production scope, which no
	// deployment reads today.
	Production bool
	// Running: a run holds the sync's lease and could write the old scope.
	Running bool
}

// ProjectReleaseStartBucketKey is a bucket binding a start created.
type ProjectReleaseStartBucketKey struct{ BucketID, ID string }

// ProjectReleaseStartCopy lists what a start added, so a failed start removes
// that and nothing else.
type ProjectReleaseStartCopy struct {
	Variables, Secrets []ProjectReleaseStartKey
	// Bindings are the managed Postgres bindings it created.
	Bindings []string
	// BucketKeys are the bucket bindings it created.
	BucketKeys []ProjectReleaseStartBucketKey
}

type ProjectReleaseStartKey struct{ AppID, Key string }

// ProjectReleaseStartStore moves a project's production from the default lane
// to a first release set (ADR-20261223170000).
type ProjectReleaseStartStore interface {
	ProjectReleaseStart(ctx context.Context, accountID, projectID string) (ProjectReleaseStart, error)
	// CopyProjectReleaseStartValues copies default values to production. It
	// is ErrConflict when either lane's values are not the planned ones, or
	// when a production value differs and replace is false.
	CopyProjectReleaseStartValues(ctx context.Context, accountID, projectID string, planned ProjectReleaseStart, replace bool) (ProjectReleaseStartCopy, error)
	// PublishFirstProjectRelease publishes members in one transaction, if the
	// default lane still matches hash and production has the same values and
	// bindings. It retires the default deployments the members replace, as any
	// production cutover does, and moves the apps' default buckets and secret
	// syncs to the production scope.
	PublishFirstProjectRelease(ctx context.Context, accountID, projectID, hash string, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error)
	// DiscardProjectReleaseStartValues removes copied values, revokes the
	// created bucket bindings and marks the created Postgres bindings for
	// deletion (PgStore; MemStore holds no Postgres bindings). It is
	// ErrConflict once the project has an active production release.
	DiscardProjectReleaseStartValues(ctx context.Context, accountID, projectID string, copied ProjectReleaseStartCopy) error
}

type releaseStartDeployment struct {
	ID      string `json:"id"`
	Scope   string `json:"scope"`
	Percent int    `json:"percent"`
}

type releaseStartValue struct {
	Scope  string `json:"scope"`
	Key    string `json:"key"`
	Digest string `json:"digest"`
	// Managed names the kind of binding that owns the value.
	Managed string `json:"managed,omitempty"`
}

type releaseStartBinding struct {
	ID       string `json:"id"`
	Scope    string `json:"scope"`
	Key      string `json:"key"`
	Database string `json:"database"`
	Access   string `json:"access"`
	Blocked  string `json:"blocked,omitempty"`
}

type releaseStartBucket struct {
	ID         string `json:"id"`
	Scope      string `json:"scope"`
	Key        string `json:"key"`
	Bucket     string `json:"bucket"`
	Name       string `json:"name"`
	Permission string `json:"permission"`
	KeyPrefix  string `json:"key_prefix"`
	Keyless    bool   `json:"keyless"`
	// Ready and BucketKeys change on their own; a hash leaves them out.
	Ready      bool `json:"ready"`
	BucketKeys int  `json:"bucket_keys"`
}

type releaseStartSync struct {
	ID     string `json:"id"`
	Scope  string `json:"scope"`
	Source string `json:"source"`
	// Running changes on its own; a hash leaves it out.
	Running bool `json:"running"`
}

type releaseStartRow struct {
	appID, slug                string
	retention                  int
	deployments                []releaseStartDeployment
	variables, secrets         []releaseStartValue
	variableCount, secretCount int
	postgres                   []releaseStartBinding
	postgresCount              int
	buckets                    []releaseStartBucket
	bucketClashes              []string
	bucketsCloning             bool
	syncs                      []releaseStartSync
	connections                []string
}

// compareReleaseStartValues returns the default keys, those of production that
// differ, how many rows the copy adds and how many exist only in production.
func compareReleaseStartValues(values []releaseStartValue) (keys, changed []string, added, extra int) {
	source, production := map[string]string{}, map[string]string{}
	for _, v := range values {
		switch {
		case v.Managed != "": // moved or reported as a connection
		case v.Scope == "production":
			production[v.Key] = v.Digest
		default:
			source[v.Key] = v.Digest
		}
	}
	for key, digest := range source {
		keys = append(keys, key)
		if have, ok := production[key]; !ok {
			added++
		} else if have != digest {
			changed = append(changed, key)
		}
	}
	for key := range production {
		if _, ok := source[key]; !ok {
			changed = append(changed, key)
			extra++
		}
	}
	slices.Sort(keys)
	slices.Sort(changed)
	return keys, changed, added, extra
}

// compareReleaseStartBindings pairs each default binding with the production
// one under its key and returns how many production ones are still missing.
func compareReleaseStartBindings(bindings []releaseStartBinding) (out []ProjectReleaseStartPostgres, missing int) {
	production := map[string]releaseStartBinding{}
	for _, b := range bindings {
		if b.Scope == "production" {
			production[b.Key] = b
		}
	}
	for _, b := range bindings {
		if b.Scope == "production" {
			continue
		}
		item := ProjectReleaseStartPostgres{SourceID: b.ID, DatabaseID: b.Database, EnvironmentKey: b.Key, Access: b.Access, Blocked: b.Blocked}
		have, ok := production[b.Key]
		delete(production, b.Key)
		switch {
		case !ok:
			missing++
		case have.Database != b.Database || have.Access != b.Access:
			item.ProductionID, item.Blocked = have.ID, ReleaseStartBindingDiffers
		default:
			item.ProductionID = have.ID
			if item.Blocked == "" {
				item.Blocked = have.Blocked
			}
		}
		out = append(out, item)
	}
	for _, b := range production {
		out = append(out, ProjectReleaseStartPostgres{ProductionID: b.ID, DatabaseID: b.Database, EnvironmentKey: b.Key, Access: b.Access, Blocked: ReleaseStartBindingDiffers})
	}
	slices.SortFunc(out, func(a, b ProjectReleaseStartPostgres) int { return strings.Compare(a.EnvironmentKey, b.EnvironmentKey) })
	return out, missing
}

func releaseStartBindingLane(bindings []releaseStartBinding, production bool) []releaseStartBinding {
	out := slices.DeleteFunc(slices.Clone(bindings), func(b releaseStartBinding) bool { return (b.Scope == "production") != production })
	for i := range out {
		out[i].Blocked = "" // passes on its own; not part of what was planned
	}
	slices.SortFunc(out, func(a, b releaseStartBinding) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// compareReleaseStartBuckets pairs the bucket bindings of the two lanes.
func compareReleaseStartBuckets(bindings []releaseStartBucket) []ProjectReleaseStartBucket {
	var out []ProjectReleaseStartBucket
	production := map[string]releaseStartBucket{}
	for _, b := range bindings {
		if b.Scope == "production" {
			production[b.Key] = b
		}
	}
	for _, b := range bindings {
		if b.Scope == "production" {
			continue
		}
		item := ProjectReleaseStartBucket{SourceID: b.ID, BucketID: b.Bucket, BucketName: b.Name, Prefix: b.Key, BucketKeys: b.BucketKeys}
		if !b.Ready {
			item.Blocked = ReleaseStartBindingNotReady
		}
		if have, ok := production[b.Key]; ok {
			delete(production, b.Key)
			item.ProductionID = have.ID
			if have.Bucket != b.Bucket || have.Permission != b.Permission || have.KeyPrefix != b.KeyPrefix || have.Keyless != b.Keyless {
				item.Blocked = ReleaseStartBindingDiffers
			}
		}
		out = append(out, item)
	}
	for _, b := range production {
		out = append(out, ProjectReleaseStartBucket{ProductionID: b.ID, BucketID: b.Bucket, BucketName: b.Name, Prefix: b.Key, BucketKeys: b.BucketKeys, Blocked: ReleaseStartBindingDiffers})
	}
	slices.SortFunc(out, func(a, b ProjectReleaseStartBucket) int { return strings.Compare(a.Prefix, b.Prefix) })
	return out
}

func releaseStartBucketLane(bindings []releaseStartBucket, production bool) []releaseStartBucket {
	out := slices.DeleteFunc(slices.Clone(bindings), func(b releaseStartBucket) bool { return (b.Scope == "production") != production })
	for i := range out {
		out[i].Ready, out[i].BucketKeys = false, 0
	}
	slices.SortFunc(out, func(a, b releaseStartBucket) int { return strings.Compare(a.Key, b.Key) })
	return out
}

func releaseStartSyncs(syncs []releaseStartSync) []ProjectReleaseStartSync {
	var out []ProjectReleaseStartSync
	for _, y := range syncs {
		out = append(out, ProjectReleaseStartSync{ID: y.ID, Source: y.Source, Production: y.Scope == "production", Running: y.Running})
	}
	slices.SortFunc(out, func(a, b ProjectReleaseStartSync) int { return strings.Compare(a.Source+a.ID, b.Source+b.ID) })
	return out
}

func releaseStartSyncLane(syncs []releaseStartSync, production bool) []releaseStartSync {
	out := slices.DeleteFunc(slices.Clone(syncs), func(y releaseStartSync) bool { return (y.Scope == "production") != production })
	for i := range out {
		out[i].Running = false
	}
	slices.SortFunc(out, func(a, b releaseStartSync) int { return strings.Compare(a.ID, b.ID) })
	return out
}

func buildProjectReleaseStart(activeID string, rows []releaseStartRow) (ProjectReleaseStart, error) {
	out := ProjectReleaseStart{ActiveReleaseID: activeID, Apps: make([]ProjectReleaseStartApp, 0, len(rows))}
	type identity struct {
		App, Source        string
		Retention          int
		Variables, Secrets []releaseStartValue
		Postgres           []releaseStartBinding
		Buckets            []releaseStartBucket
		Syncs              []releaseStartSync
		Connections        []string
	}
	identities := make([]identity, 0, len(rows))
	production := make([]any, 0, 5*len(rows))
	slices.SortFunc(rows, func(a, b releaseStartRow) int { return strings.Compare(a.slug, b.slug) })
	for _, row := range rows {
		app := ProjectReleaseStartApp{AppID: row.appID, Slug: row.slug, RetentionSeconds: row.retention, Connections: row.connections,
			Buckets: compareReleaseStartBuckets(row.buckets), BucketClashes: row.bucketClashes, BucketsCloning: row.bucketsCloning, Syncs: releaseStartSyncs(row.syncs)}
		for _, d := range row.deployments {
			if d.Scope == "production" {
				app.ProductionServing = true
				continue
			}
			app.RoutedDeployments++
			if d.Percent == 100 {
				app.SourceDeploymentID = d.ID
			}
		}
		if app.RoutedDeployments != 1 {
			app.SourceDeploymentID = ""
		}
		var variables, secrets int
		app.Variables, app.ChangedVariables, variables, app.ProductionOnlyVariables = compareReleaseStartValues(row.variables)
		app.Secrets, app.ChangedSecrets, secrets, app.ProductionOnlySecrets = compareReleaseStartValues(row.secrets)
		app.Postgres, app.PostgresBindingCount = compareReleaseStartBindings(row.postgres)
		app.PostgresBindingCount += row.postgresCount
		if len(app.Connections) == 0 && slices.ContainsFunc(row.secrets, func(v releaseStartValue) bool {
			return v.Managed == "object_storage" && len(app.Buckets) == 0 || v.Managed == "postgres" && len(app.Postgres) == 0
		}) {
			app.Connections = []string{"managed_secret"}
		}
		app.MissingValues = variables + secrets
		app.VariableCount, app.SecretCount = row.variableCount+variables, row.secretCount+secrets
		out.Apps = append(out.Apps, app)
		identities = append(identities, identity{App: app.AppID, Source: app.SourceDeploymentID, Retention: app.RetentionSeconds,
			Variables: releaseStartLane(row.variables, false), Secrets: releaseStartLane(row.secrets, false),
			Postgres: releaseStartBindingLane(row.postgres, false), Buckets: releaseStartBucketLane(row.buckets, false), Syncs: releaseStartSyncLane(row.syncs, false), Connections: app.Connections})
		production = append(production, releaseStartLane(row.variables, true), releaseStartLane(row.secrets, true),
			releaseStartBindingLane(row.postgres, true), releaseStartBucketLane(row.buckets, true), releaseStartSyncLane(row.syncs, true))
	}
	var err error
	if out.Hash, err = releaseStartHash(identities); err != nil {
		return ProjectReleaseStart{}, err
	}
	out.ProductionHash, err = releaseStartHash(production)
	return out, err
}

func releaseStartHash(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// releaseStartLane returns the production values, or the default ones.
func releaseStartLane(values []releaseStartValue, production bool) []releaseStartValue {
	out := slices.DeleteFunc(slices.Clone(values), func(v releaseStartValue) bool { return (v.Scope == "production") != production })
	slices.SortFunc(out, func(a, b releaseStartValue) int { return strings.Compare(a.Key, b.Key) })
	return out
}

func (p ProjectReleaseStart) valuesChanged() bool {
	return slices.ContainsFunc(p.Apps, func(a ProjectReleaseStartApp) bool {
		return len(a.ChangedVariables)+len(a.ChangedSecrets) > 0
	})
}

// copyable reports whether the lanes still hold the planned values.
func (p ProjectReleaseStart) copyable(planned ProjectReleaseStart, replace bool) bool {
	return p.Hash == planned.Hash && p.ProductionHash == planned.ProductionHash && p.ActiveReleaseID == "" && (replace || !p.valuesChanged())
}

// publishable reports whether members can replace the default lane: the lane
// is the one the caller planned, and production has exactly its values.
func (p ProjectReleaseStart) publishable(hash string) bool {
	return p.Hash == hash && p.ActiveReleaseID == "" && !p.valuesChanged() && !slices.ContainsFunc(p.Apps, func(a ProjectReleaseStartApp) bool {
		return a.SourceDeploymentID == "" || a.ProductionServing || a.MissingValues > 0 || a.BucketsCloning || len(a.Connections)+len(a.BucketClashes) > 0 ||
			slices.ContainsFunc(a.Syncs, func(y ProjectReleaseStartSync) bool { return y.Production || y.Running }) ||
			slices.ContainsFunc(a.Buckets, func(b ProjectReleaseStartBucket) bool { return b.ProductionID == "" || b.Blocked != "" }) ||
			slices.ContainsFunc(a.Postgres, func(b ProjectReleaseStartPostgres) bool { return b.ProductionID == "" || b.Blocked != "" })
	})
}

func projectReleaseStartTx(ctx context.Context, tx pgx.Tx, accountID, projectID string) (ProjectReleaseStart, []pgtype.UUID, error) {
	var activeID string
	if err := tx.QueryRow(ctx, `select coalesce((select id::text from project_release_sets
		where project_id = p.id and environment_slug = 'production' and active), '')
		from projects p where p.id = $1 and p.account_id = $2 for update`, projectID, accountID).Scan(&activeID); err != nil {
		return ProjectReleaseStart{}, nil, mapErr(err)
	}
	apps, err := projectEnvironmentAppIDsDB(ctx, tx, accountID, projectID, "production")
	if err != nil {
		return ProjectReleaseStart{}, nil, err
	}
	ids := make([]pgtype.UUID, 0, len(apps))
	for _, id := range apps {
		ids = append(ids, mustPgUUID(id))
	}
	read, err := sqlc.New().ReadProjectReleaseStart(ctx, tx, sqlc.ReadProjectReleaseStartParams{
		AccountID: mustPgUUID(accountID), ProjectID: mustPgUUID(projectID), AppIds: ids})
	if err != nil {
		return ProjectReleaseStart{}, nil, fmt.Errorf("state: read project release start: %w", mapErr(err))
	}
	rows := make([]releaseStartRow, 0, len(read))
	for _, r := range read {
		row := releaseStartRow{appID: r.AppID, slug: r.Slug, retention: int(r.RetentionSeconds), connections: r.Connections,
			variableCount: int(r.VariableCount), secretCount: int(r.SecretCount), postgresCount: int(r.PostgresBindingCount), bucketClashes: r.BucketClashes, bucketsCloning: r.BucketsCloning}
		for raw, into := range map[*[]byte]any{&r.Deployments: &row.deployments, &r.Variables: &row.variables, &r.Secrets: &row.secrets,
			&r.PostgresBindings: &row.postgres, &r.BucketBindings: &row.buckets, &r.SecretSyncs: &row.syncs} {
			if err := json.Unmarshal(*raw, into); err != nil {
				return ProjectReleaseStart{}, nil, fmt.Errorf("state: decode project release start: %w", err)
			}
		}
		rows = append(rows, row)
	}
	plan, err := buildProjectReleaseStart(activeID, rows)
	return plan, ids, err
}

func (s *PgStore) releaseStartTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("state: project release start begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(tx); err != nil {
		return err
	}
	return mapErr(tx.Commit(ctx))
}

func (s *PgStore) ProjectReleaseStart(ctx context.Context, accountID, projectID string) (out ProjectReleaseStart, err error) {
	err = s.releaseStartTx(ctx, func(tx pgx.Tx) error {
		out, _, err = projectReleaseStartTx(ctx, tx, accountID, projectID)
		return err
	})
	return out, err
}

func (s *PgStore) CopyProjectReleaseStartValues(ctx context.Context, accountID, projectID string, planned ProjectReleaseStart, replace bool) (ProjectReleaseStartCopy, error) {
	var copied ProjectReleaseStartCopy
	err := s.releaseStartTx(ctx, func(tx pgx.Tx) error {
		plan, apps, err := projectReleaseStartTx(ctx, tx, accountID, projectID)
		if err != nil {
			return err
		}
		if !plan.copyable(planned, replace) {
			return ErrConflict
		}
		q := sqlc.New()
		if replace {
			if err := q.DeleteStaleProjectReleaseStartVariables(ctx, tx, apps); err != nil {
				return mapErr(err)
			}
			if err := q.DeleteStaleProjectReleaseStartSecrets(ctx, tx, apps); err != nil {
				return mapErr(err)
			}
		}
		variables, err := q.CopyProjectReleaseStartVariables(ctx, tx, apps)
		if err != nil {
			return fmt.Errorf("state: copy release start variables: %w", mapErr(err))
		}
		for _, v := range variables {
			copied.Variables = append(copied.Variables, ProjectReleaseStartKey{AppID: v.AppID, Key: v.Key})
		}
		secrets, err := q.CopyProjectReleaseStartSecrets(ctx, tx, apps)
		if err != nil {
			return fmt.Errorf("state: copy release start secrets: %w", mapErr(err))
		}
		for _, v := range secrets {
			copied.Secrets = append(copied.Secrets, ProjectReleaseStartKey{AppID: v.AppID, Key: v.Key})
		}
		return nil
	})
	if err != nil {
		return ProjectReleaseStartCopy{}, err
	}
	return copied, nil
}

func (s *PgStore) PublishFirstProjectRelease(ctx context.Context, accountID, projectID, hash string, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error) {
	var release ProjectReleaseSet
	expectedActive := ""
	err := s.releaseStartTx(ctx, func(tx pgx.Tx) (err error) {
		if err := lockReleaseStartSyncs(ctx, tx, accountID, projectID); err != nil {
			return err
		}
		owner := sqlc.LockProjectReleaseStartBucketsParams{AccountID: mustPgUUID(accountID), ProjectID: mustPgUUID(projectID)}
		if err := sqlc.New().LockProjectReleaseStartBuckets(ctx, tx, owner); err != nil {
			return fmt.Errorf("state: lock release start buckets: %w", mapErr(err))
		}
		if err := lockReleaseStartValues(ctx, tx, members); err != nil {
			return err
		}
		release, err = publishProjectReleaseSetTx(ctx, tx, accountID, projectID, "production", &expectedActive, nil, ttlSeconds, members, false,
			func(ctx context.Context, tx pgx.Tx) error {
				plan, apps, err := projectReleaseStartTx(ctx, tx, accountID, projectID)
				if err != nil {
					return err
				}
				if !plan.publishable(hash) {
					return ErrConflict
				}
				if err := sqlc.New().MoveProjectReleaseStartBuckets(ctx, tx, apps); err != nil {
					return fmt.Errorf("state: move release start buckets: %w", mapErr(err))
				}
				if err := sqlc.New().MoveProjectReleaseStartSyncs(ctx, tx, apps); err != nil {
					return fmt.Errorf("state: move release start secret syncs: %w", mapErr(err))
				}
				return nil
			})
		if err != nil {
			return err
		}
		for _, member := range release.Members {
			if err := retireReleaseStartDefaultTx(ctx, tx, member); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	return release, nil
}

// lockReleaseStartSyncs holds new secret syncs and new runs until the release
// commits, so each one is either seen by the final check or starts after it.
func lockReleaseStartSyncs(ctx context.Context, tx pgx.Tx, accountID, projectID string) error {
	account := mustPgUUID(accountID)
	if err := sqlc.New().LockSecretSyncOwner(ctx, tx, account); err != nil {
		return fmt.Errorf("state: hold new secret syncs: %w", mapErr(err))
	}
	if err := sqlc.New().LockProjectReleaseStartSyncs(ctx, tx, sqlc.LockProjectReleaseStartSyncsParams{AccountID: account, ProjectID: mustPgUUID(projectID)}); err != nil {
		return fmt.Errorf("state: lock release start secret syncs: %w", mapErr(err))
	}
	return nil
}

// lockReleaseStartValues holds every value write of the members' production
// lane (trigger atomic_config_value_write takes the same locks) until the
// release commits: a write the final check missed then starts after the
// release is visible. It runs before any row lock, as a value write takes its
// lock before the app row's.
func lockReleaseStartValues(ctx context.Context, tx pgx.Tx, members []ProjectReleaseMember) error {
	apps := make([]string, 0, len(members))
	for _, member := range members {
		apps = append(apps, member.AppID)
	}
	slices.Sort(apps)
	for _, app := range apps {
		id, err := operationUUID(app)
		if err != nil {
			return ErrInvalidArgument
		}
		for _, scope := range []string{DefaultEnvScope, "production"} {
			if err := sqlc.New().LockAppConfigScope(ctx, tx, sqlc.LockAppConfigScopeParams{AppID: id, Scope: scope}); err != nil {
				return mapErr(err)
			}
		}
	}
	return nil
}

// retireReleaseStartDefaultTx ends the default deployment a member replaces,
// which would otherwise keep its workers and instance floor running beside the
// release. It stays reachable by revision for the app's pin window.
func retireReleaseStartDefaultTx(ctx context.Context, tx pgx.Tx, member ProjectReleaseMember) error {
	q, app, target := sqlc.New(), mustPgUUID(member.AppID), mustPgUUID(member.DeploymentID)
	ttl, err := q.AppRevisionPinTTL(ctx, tx, app)
	if err != nil {
		return mapErr(err)
	}
	if err := q.RetainServingDeploymentSiblings(ctx, tx, sqlc.RetainServingDeploymentSiblingsParams{AppID: app, Scope: DefaultEnvScope, TargetID: target, Ttl: ttl}); err != nil {
		return fmt.Errorf("state: retain replaced default deployment: %w", mapErr(err))
	}
	return mapErr(retireOtherProductionLiteralTx(ctx, tx, member.AppID, DefaultEnvScope, member.DeploymentID))
}

func (s *PgStore) DiscardProjectReleaseStartValues(ctx context.Context, accountID, projectID string, copied ProjectReleaseStartCopy) error {
	return s.releaseStartTx(ctx, func(tx pgx.Tx) error {
		plan, _, err := projectReleaseStartTx(ctx, tx, accountID, projectID)
		if err != nil {
			return err
		}
		if plan.ActiveReleaseID != "" {
			return ErrConflict
		}
		for _, key := range copied.BucketKeys {
			if _, err := revokeObjectS3ComputeBindingTx(ctx, tx, accountID, key.BucketID, key.ID); err != nil && !errors.Is(err, ErrNotFound) {
				return fmt.Errorf("state: revoke release start bucket key: %w", err)
			}
		}
		q := sqlc.New()
		apps, keys := splitReleaseStartKeys(copied.Variables)
		if err := q.DeleteCopiedProjectReleaseStartVariables(ctx, tx, sqlc.DeleteCopiedProjectReleaseStartVariablesParams{AppIds: apps, Keys: keys}); err != nil {
			return mapErr(err)
		}
		if len(copied.Bindings) > 0 {
			ids := make([]pgtype.UUID, len(copied.Bindings))
			for i, id := range copied.Bindings {
				ids[i] = mustPgUUID(id)
			}
			if err := q.MarkProjectReleaseStartBindingsDeleting(ctx, tx, sqlc.MarkProjectReleaseStartBindingsDeletingParams{Ids: ids, AccountID: mustPgUUID(accountID)}); err != nil {
				return mapErr(err)
			}
		}
		apps, keys = splitReleaseStartKeys(copied.Secrets)
		return mapErr(q.DeleteCopiedProjectReleaseStartSecrets(ctx, tx, sqlc.DeleteCopiedProjectReleaseStartSecretsParams{AppIds: apps, Keys: keys}))
	})
}

func splitReleaseStartKeys(copied []ProjectReleaseStartKey) (apps []pgtype.UUID, keys []string) {
	apps, keys = make([]pgtype.UUID, 0, len(copied)), make([]string, 0, len(copied))
	for _, c := range copied {
		apps, keys = append(apps, mustPgUUID(c.AppID)), append(keys, c.Key)
	}
	return apps, keys
}

func releaseStartDigest(value []byte) string {
	sum := md5.Sum(value) //nolint:gosec // see import
	return hex.EncodeToString(sum[:])
}
