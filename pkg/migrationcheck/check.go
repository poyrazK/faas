package migrationcheck

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal/lockrisk"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is what a deploy's check reads and writes.
type Store interface {
	state.MigrationCheckStore
	AppByID(ctx context.Context, id string) (state.App, error)
	LiveDeploymentForScope(ctx context.Context, appID, scope string) (state.Deployment, error)
}

// Source is one deploy's source archive.
type Source struct {
	AppID, Scope string
	Path, Root   string
	// Accepted lets the deploy go on with risks its app blocks.
	Accepted bool
}

// Run compares a source's migrations with the serving release's. It never
// fails: what it cannot read makes the check unavailable.
func Run(ctx context.Context, store Store, in Source) (out state.MigrationCheckRecord, err error) {
	defer func() {
		// The parser runs customer SQL; a deploy must survive whatever it does.
		if p := recover(); p != nil {
			out.Status, out.Risks, err = api.MigrationCheckUnavailable, nil, fmt.Errorf("migration check: %v", p)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, api.MigrationCheckTimeoutSecs*time.Second)
	defer cancel()
	out.Status, out.Policy, out.Accepted = api.MigrationCheckUnavailable, api.MigrationCheckPolicyWarn, in.Accepted
	app, err := store.AppByID(ctx, in.AppID)
	if err != nil {
		return out, fmt.Errorf("migration check: read app: %w", err)
	}
	out.Policy = api.EffectiveMigrationCheckPolicy(app.Manifest.MigrationCheck)
	if app.PreviewOfSlug != "" {
		// Nothing depends on the release a preview serves.
		out.Policy = api.MigrationCheckPolicyWarn
	}
	known, status, err := baseline(ctx, store, in, &out)
	if err != nil {
		return out, err
	}
	//nolint:forbidigo // in.Path is a server-created spool path.
	archive, err := os.Open(in.Path)
	if err != nil {
		return out, fmt.Errorf("migration check: open source: %w", err)
	}
	defer func() { _ = archive.Close() }()
	files, err := ReadArchive(ctx, archive, in.Root, known)
	if err != nil {
		return out, fmt.Errorf("migration check: %w", err)
	}
	for _, file := range files {
		out.Hashes = append(out.Hashes, file.Hash)
	}
	out.Migrations = len(files)
	switch {
	case len(files) == 0:
		out.Status = api.MigrationCheckNoMigrations
	case known == nil:
		out.Status = status
	default:
		analyze(ctx, files, &out)
	}
	return out, nil
}

// baseline returns the hashes of the serving release's migrations, or nil and
// the reason there are none to compare with.
func baseline(ctx context.Context, store Store, in Source, out *state.MigrationCheckRecord) (map[string]bool, string, error) {
	scope := in.Scope
	if scope == "" {
		scope = api.DefaultEnvScope
	}
	serving, err := store.LiveDeploymentForScope(ctx, in.AppID, scope)
	if errors.Is(err, state.ErrNotFound) {
		return nil, api.MigrationCheckFirstRelease, nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("migration check: read serving release: %w", err)
	}
	out.BaselineDeploymentID = serving.ID
	record, err := store.DeploymentMigrationCheck(ctx, serving.ID)
	if errors.Is(err, state.ErrNotFound) || err == nil && record.Status == api.MigrationCheckUnavailable {
		return nil, api.MigrationCheckNoBaseline, nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("migration check: read serving release's migrations: %w", err)
	}
	known := make(map[string]bool, len(record.Hashes))
	for _, hash := range record.Hashes {
		known[hash] = true
	}
	return known, "", nil
}

func analyze(ctx context.Context, files []File, out *state.MigrationCheckRecord) {
	out.Status = api.MigrationCheckClear
	release := lockrisk.Release{Exists: func(table string) bool { return olderNames(files, table) }}
	for _, file := range files {
		if !file.New {
			continue
		}
		out.NewMigrations = append(out.NewMigrations, file.Path)
		if file.Unread || ctx.Err() != nil { // Out of time: say what was not read.
			out.Unread = append(out.Unread, file.Path)
			continue
		}
		risks, err := release.Analyze(file.Path, file.SQL)
		if err != nil {
			// Another database's SQL, or a template.
			out.Unread = append(out.Unread, file.Path)
			continue
		}
		out.Risks = append(out.Risks, risks...)
	}
	if len(out.Risks) > 0 {
		out.Status = api.MigrationCheckRisky
	}
	// What breaks the serving release comes first.
	slices.SortStableFunc(out.Risks, func(a, b api.MigrationRisk) int { return rank(a) - rank(b) })
	out.NewMigrations, out.Truncated = limit(out.NewMigrations, out.Truncated)
	out.Unread, out.Truncated = limit(out.Unread, out.Truncated)
	out.Risks, out.Truncated = limit(out.Risks, out.Truncated)
}

// olderNames reports whether a migration the serving release has names table,
// or could not be read.
func olderNames(files []File, table string) bool {
	word := regexp.MustCompile(`(?i)(^|[^\pL\pN_])` + regexp.QuoteMeta(table) + `($|[^\pL\pN_])`)
	return slices.ContainsFunc(files, func(f File) bool { return f.OldUnread || !f.New && word.MatchString(f.Old) })
}

func rank(risk api.MigrationRisk) int {
	if risk.Effect == api.MigrationRiskBreaksServing {
		return 0
	}
	return 1
}

func limit[T any](in []T, truncated bool) ([]T, bool) {
	if len(in) > api.MigrationCheckMaxListed {
		return in[:api.MigrationCheckMaxListed], true
	}
	return in, truncated
}

// Problem refuses a deploy whose app blocks risky migrations.
func Problem(check state.MigrationCheckRecord) *api.Problem {
	if check.Policy != api.MigrationCheckPolicyBlock || check.Status != api.MigrationCheckRisky || check.Accepted {
		return nil
	}
	return api.ErrMigrationRisks(check.Risks)
}

// Response is a record as the API reports it.
func Response(r state.MigrationCheckRecord) api.MigrationCheck {
	out := api.MigrationCheck{DeploymentID: r.DeploymentID, Status: r.Status, Policy: r.Policy, BaselineDeploymentID: r.BaselineDeploymentID,
		Migrations: r.Migrations, NewMigrations: r.NewMigrations, Risks: r.Risks, Truncated: r.Truncated, Unread: r.Unread,
		Accepted: r.Accepted, Note: api.MigrationCheckNote(r.Status)}
	if out.NewMigrations == nil {
		out.NewMigrations = []string{}
	}
	if out.Risks == nil {
		out.Risks = []api.MigrationRisk{}
	}
	if out.Unread == nil {
		out.Unread = []string{}
	}
	if !r.CreatedAt.IsZero() {
		out.CheckedAt = &r.CreatedAt
	}
	return out
}
