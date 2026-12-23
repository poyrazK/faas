// adr: 20261223170000 — start a project's first production release.
package state

import (
	"context"
	"crypto/md5" //nolint:gosec // content comparison, not security; matches the query
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	Hash            string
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
	// Connections are resources bound to the default lane that cannot be
	// copied as plain values (postgres, object_storage, ...).
	Connections []string
	// VariableCount and SecretCount are the app's totals after the copy,
	// across every scope, as plan limits count them.
	VariableCount, SecretCount int
}

// ProjectReleaseStartCopy lists the values a start inserted, so a failed start
// removes those and nothing else.
type ProjectReleaseStartCopy struct {
	Variables, Secrets []ProjectReleaseStartKey
}

type ProjectReleaseStartKey struct{ AppID, Key string }

// ProjectReleaseStartStore moves a project's production from the default lane
// to a first release set (ADR-20261223170000).
type ProjectReleaseStartStore interface {
	ProjectReleaseStart(ctx context.Context, accountID, projectID string) (ProjectReleaseStart, error)
	// CopyProjectReleaseStartValues copies default values to production. It
	// is ErrConflict when hash no longer matches, or when a production value
	// differs and replace is false.
	CopyProjectReleaseStartValues(ctx context.Context, accountID, projectID, hash string, replace bool) (ProjectReleaseStartCopy, error)
	// PublishFirstProjectRelease publishes members in one transaction, if the
	// default lane still matches hash and production has the same values.
	PublishFirstProjectRelease(ctx context.Context, accountID, projectID, hash string, ttlSeconds int, members []ProjectReleaseMember) (ProjectReleaseSet, error)
	// DiscardProjectReleaseStartValues removes copied values. It is
	// ErrConflict once the project has an active production release.
	DiscardProjectReleaseStartValues(ctx context.Context, accountID, projectID string, copied ProjectReleaseStartCopy) error
}

type releaseStartDeployment struct {
	ID      string `json:"id"`
	Scope   string `json:"scope"`
	Percent int    `json:"percent"`
}

type releaseStartValue struct {
	Scope   string `json:"scope"`
	Key     string `json:"key"`
	Digest  string `json:"digest"`
	Managed bool   `json:"managed,omitempty"`
}

type releaseStartRow struct {
	appID, slug                string
	retention                  int
	deployments                []releaseStartDeployment
	variables, secrets         []releaseStartValue
	variableCount, secretCount int
	connections                []string
}

// compareReleaseStartValues returns the default keys, those of production that
// differ, and how many rows the copy adds.
func compareReleaseStartValues(values []releaseStartValue) (keys, changed []string, added int) {
	source, production := map[string]string{}, map[string]string{}
	for _, v := range values {
		switch {
		case v.Managed: // reported as a connection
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
		}
	}
	slices.Sort(keys)
	slices.Sort(changed)
	return keys, changed, added
}

func buildProjectReleaseStart(activeID string, rows []releaseStartRow) (ProjectReleaseStart, error) {
	out := ProjectReleaseStart{ActiveReleaseID: activeID, Apps: make([]ProjectReleaseStartApp, 0, len(rows))}
	type identity struct {
		App, Source        string
		Retention          int
		Variables, Secrets []releaseStartValue
		Connections        []string
	}
	identities := make([]identity, 0, len(rows))
	slices.SortFunc(rows, func(a, b releaseStartRow) int { return strings.Compare(a.slug, b.slug) })
	for _, row := range rows {
		app := ProjectReleaseStartApp{AppID: row.appID, Slug: row.slug, RetentionSeconds: row.retention, Connections: row.connections}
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
		app.Variables, app.ChangedVariables, variables = compareReleaseStartValues(row.variables)
		app.Secrets, app.ChangedSecrets, secrets = compareReleaseStartValues(row.secrets)
		if slices.ContainsFunc(row.secrets, func(v releaseStartValue) bool { return v.Managed }) && len(app.Connections) == 0 {
			app.Connections = []string{"managed_secret"}
		}
		app.VariableCount, app.SecretCount = row.variableCount+variables, row.secretCount+secrets
		out.Apps = append(out.Apps, app)
		identities = append(identities, identity{App: app.AppID, Source: app.SourceDeploymentID, Retention: app.RetentionSeconds,
			Variables: defaultReleaseStartValues(row.variables), Secrets: defaultReleaseStartValues(row.secrets), Connections: app.Connections})
	}
	raw, err := json.Marshal(identities)
	if err != nil {
		return ProjectReleaseStart{}, err
	}
	sum := sha256.Sum256(raw)
	out.Hash = hex.EncodeToString(sum[:])
	return out, nil
}

func defaultReleaseStartValues(values []releaseStartValue) []releaseStartValue {
	out := slices.DeleteFunc(slices.Clone(values), func(v releaseStartValue) bool { return v.Scope == "production" })
	slices.SortFunc(out, func(a, b releaseStartValue) int { return strings.Compare(a.Key, b.Key) })
	return out
}

func (p ProjectReleaseStart) valuesChanged() bool {
	return slices.ContainsFunc(p.Apps, func(a ProjectReleaseStartApp) bool {
		return len(a.ChangedVariables)+len(a.ChangedSecrets) > 0
	})
}

// publishable reports whether members can replace the default lane: the lane
// is the one the caller planned, and production has exactly its values.
func (p ProjectReleaseStart) publishable(hash string) bool {
	return p.Hash == hash && p.ActiveReleaseID == "" && !p.valuesChanged() && !slices.ContainsFunc(p.Apps, func(a ProjectReleaseStartApp) bool {
		return a.SourceDeploymentID == "" || a.ProductionServing || len(a.Connections) > 0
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
			variableCount: int(r.VariableCount), secretCount: int(r.SecretCount)}
		for raw, into := range map[*[]byte]any{&r.Deployments: &row.deployments, &r.Variables: &row.variables, &r.Secrets: &row.secrets} {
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

func (s *PgStore) CopyProjectReleaseStartValues(ctx context.Context, accountID, projectID, hash string, replace bool) (ProjectReleaseStartCopy, error) {
	var copied ProjectReleaseStartCopy
	err := s.releaseStartTx(ctx, func(tx pgx.Tx) error {
		plan, apps, err := projectReleaseStartTx(ctx, tx, accountID, projectID)
		if err != nil {
			return err
		}
		if plan.Hash != hash || plan.ActiveReleaseID != "" || plan.valuesChanged() && !replace {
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
		release, err = publishProjectReleaseSetTx(ctx, tx, accountID, projectID, "production", &expectedActive, nil, ttlSeconds, members, false,
			func(ctx context.Context, tx pgx.Tx) error {
				plan, _, err := projectReleaseStartTx(ctx, tx, accountID, projectID)
				if err != nil {
					return err
				}
				if !plan.publishable(hash) {
					return ErrConflict
				}
				return nil
			})
		return err
	})
	if err != nil {
		return ProjectReleaseSet{}, err
	}
	return release, nil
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
		q := sqlc.New()
		apps, keys := splitReleaseStartKeys(copied.Variables)
		if err := q.DeleteCopiedProjectReleaseStartVariables(ctx, tx, sqlc.DeleteCopiedProjectReleaseStartVariablesParams{AppIds: apps, Keys: keys}); err != nil {
			return mapErr(err)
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
