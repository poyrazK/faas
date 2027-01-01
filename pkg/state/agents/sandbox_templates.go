package agents

// Sandbox templates (ADR-20261027090013): a named Dockerfile build an account
// starts sessions from. Each template owns one platform-managed app
// (apps.sandbox_template) whose deployments are its builds; apid is the only
// writer of both.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrTemplateExists is a create for a name the account already uses.
var ErrTemplateExists = errors.New("agents: sandbox template already exists")

// Errors of a template's tags (ADR-20270102090000 §1).
var (
	// ErrTemplateVersionNotFound: the template has no such tag or build.
	ErrTemplateVersionNotFound = errors.New("agents: sandbox template has no such version")
	// ErrTemplateTagLimit: the template has its plan's tags already.
	ErrTemplateTagLimit = errors.New("agents: sandbox template tag limit")
)

// SandboxTemplateSpec is what a template runs at session boot.
type SandboxTemplateSpec struct {
	// StartCmd runs in the background when a session boots; ReadyCmd is
	// polled until it exits 0, for at most ReadyTimeoutSec, before the
	// session is ready. Both are optional.
	StartCmd        string `json:"start_cmd,omitempty"`
	ReadyCmd        string `json:"ready_cmd,omitempty"`
	ReadyTimeoutSec int    `json:"ready_timeout_s,omitempty"`
}

// SandboxJobTemplateBuild captures the build and boot commands selected for a job.
type SandboxJobTemplateBuild struct {
	BuildID string `json:"build_id"`
	SandboxTemplateSpec
}

// SandboxTemplate is a template with its build state.
type SandboxTemplate struct {
	ID        string
	AccountID string
	Name      string
	AppID     string
	AppSlug   string
	SandboxTemplateSpec
	CreatedAt time.Time
	UpdatedAt time.Time
	// BuildID, BuildStatus and BuildError describe the newest build (a
	// deployment of the template's app); empty before the first one.
	BuildID     string
	BuildStatus string
	BuildError  string
	// LiveDeploymentID and LiveRootfsKey are the newest finished build,
	// what a session boots; empty until one finishes.
	LiveDeploymentID string
	LiveRootfsKey    string
	LiveBuiltAt      *time.Time
	// Tags name builds (ADR-20270102090000 §1), by tag.
	Tags []SandboxTemplateTag
	// Pinned says the live build and the commands above are a version's,
	// which AtVersion picked, not the newest.
	Pinned bool
}

// SandboxTemplateTag is a tag and the build it names.
type SandboxTemplateTag struct {
	Tag       string
	BuildID   string
	UpdatedAt time.Time
}

// SandboxTemplateBuild is one build of a template, with the commands it was
// built with. Available says sessions can start from it.
type SandboxTemplateBuild struct {
	ID        string
	Status    string
	Error     string
	CreatedAt time.Time
	Available bool
	RootfsKey string
	Tags      []string
	SandboxTemplateSpec
}

// Tag returns the build tag names, or "".
func (t SandboxTemplate) Tag(tag string) string {
	for _, g := range t.Tags {
		if g.Tag == tag {
			return g.BuildID
		}
	}
	return ""
}

// AtVersion is the template as sessions of build b boot it.
func (t SandboxTemplate) AtVersion(b SandboxTemplateBuild) SandboxTemplate {
	t.LiveDeploymentID, t.LiveRootfsKey, t.LiveBuiltAt = b.ID, b.RootfsKey, &b.CreatedAt
	t.SandboxTemplateSpec, t.Pinned = b.SandboxTemplateSpec, true
	return t
}

// Ready reports whether sessions can start from the template.
func (t SandboxTemplate) Ready() bool { return t.LiveRootfsKey != "" }

// CreateSandboxTemplate records a template over its build app.
func (s *Store) CreateSandboxTemplate(ctx context.Context, accountID, name, appID string, spec SandboxTemplateSpec) (string, error) {
	id, err := s.q.InsertSandboxTemplate(ctx, s.pool, sqlc.InsertSandboxTemplateParams{AccountID: accountID, Name: name, AppID: appID,
		StartCmd: optText(spec.StartCmd), ReadyCmd: optText(spec.ReadyCmd), ReadyTimeoutS: int32(spec.ReadyTimeoutSec)})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrTemplateExists
	}
	if err != nil {
		return "", fmt.Errorf("insert sandbox template: %w", err)
	}
	return id, nil
}

// UpdateSandboxTemplateSpec replaces a template's start and ready commands.
func (s *Store) UpdateSandboxTemplateSpec(ctx context.Context, accountID, name string, spec SandboxTemplateSpec) error {
	n, err := s.q.UpdateSandboxTemplateCommands(ctx, s.pool, sqlc.UpdateSandboxTemplateCommandsParams{AccountID: accountID, Name: name,
		StartCmd: optText(spec.StartCmd), ReadyCmd: optText(spec.ReadyCmd), ReadyTimeoutS: int32(spec.ReadyTimeoutSec)})
	if err != nil {
		return fmt.Errorf("update sandbox template: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteSandboxTemplate removes a template and returns its build app, which
// the caller deletes.
func (s *Store) DeleteSandboxTemplate(ctx context.Context, accountID, name string) (string, error) {
	appID, err := s.q.DeleteSandboxTemplate(ctx, s.pool, sqlc.DeleteSandboxTemplateParams{AccountID: accountID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("delete sandbox template: %w", err)
	}
	return appID, nil
}

// SandboxTemplates lists an account's templates by name.
func (s *Store) SandboxTemplates(ctx context.Context, accountID string) ([]SandboxTemplate, error) {
	return s.sandboxTemplates(ctx, accountID, "")
}

// SandboxTemplate returns one of the account's templates.
func (s *Store) SandboxTemplate(ctx context.Context, accountID, name string) (SandboxTemplate, error) {
	if name == "" {
		return SandboxTemplate{}, ErrNotFound
	}
	rows, err := s.sandboxTemplates(ctx, accountID, name)
	if err != nil {
		return SandboxTemplate{}, err
	}
	if len(rows) == 0 {
		return SandboxTemplate{}, ErrNotFound
	}
	return rows[0], nil
}

func (s *Store) sandboxTemplates(ctx context.Context, accountID, name string) ([]SandboxTemplate, error) {
	rows, err := s.q.ListSandboxTemplates(ctx, s.pool, sqlc.ListSandboxTemplatesParams{AccountID: accountID, Name: name})
	if err != nil {
		return nil, fmt.Errorf("list sandbox templates: %w", err)
	}
	tagRows, err := s.q.ListSandboxTemplateTags(ctx, s.pool, sqlc.ListSandboxTemplateTagsParams{AccountID: accountID, Name: name})
	if err != nil {
		return nil, fmt.Errorf("list sandbox template tags: %w", err)
	}
	tags := map[string][]SandboxTemplateTag{}
	for _, r := range tagRows {
		tags[r.Name] = append(tags[r.Name], SandboxTemplateTag{Tag: r.Tag, BuildID: r.BuildID, UpdatedAt: r.UpdatedAt.Time.UTC()})
	}
	out := make([]SandboxTemplate, 0, len(rows))
	for _, r := range rows {
		t := SandboxTemplate{ID: r.ID, AccountID: accountID, Name: r.Name, AppID: r.AppID, AppSlug: r.AppSlug,
			SandboxTemplateSpec: SandboxTemplateSpec{StartCmd: r.StartCmd, ReadyCmd: r.ReadyCmd, ReadyTimeoutSec: int(r.ReadyTimeoutS)},
			CreatedAt:           r.CreatedAt.Time.UTC(), UpdatedAt: r.UpdatedAt.Time.UTC(),
			BuildID: r.BuildID, BuildStatus: r.BuildStatus, BuildError: r.BuildError,
			LiveDeploymentID: r.LiveDeploymentID, LiveRootfsKey: r.LiveRootfsKey, Tags: tags[r.Name]}
		if r.LiveBuiltAt.Valid {
			at := r.LiveBuiltAt.Time.UTC()
			t.LiveBuiltAt = &at
		}
		out = append(out, t)
	}
	return out, nil
}

// SandboxTemplateBuilds lists a template's newest builds, newest first.
func (s *Store) SandboxTemplateBuilds(ctx context.Context, accountID, name string, max int) ([]SandboxTemplateBuild, error) {
	return s.sandboxTemplateBuilds(ctx, s.pool, accountID, name, "", max)
}

// SandboxTemplateBuild is the build version names: a tag or a build's id.
func (s *Store) SandboxTemplateBuild(ctx context.Context, accountID, name, version string) (SandboxTemplateBuild, error) {
	return s.sandboxTemplateBuild(ctx, s.pool, accountID, name, version)
}

func (s *Store) sandboxTemplateBuild(ctx context.Context, db sqlc.DBTX, accountID, name, version string) (SandboxTemplateBuild, error) {
	if version == "" {
		return SandboxTemplateBuild{}, ErrTemplateVersionNotFound
	}
	builds, err := s.sandboxTemplateBuilds(ctx, db, accountID, name, version, 1)
	if err != nil {
		return SandboxTemplateBuild{}, err
	}
	if len(builds) == 0 {
		return SandboxTemplateBuild{}, ErrTemplateVersionNotFound
	}
	return builds[0], nil
}

func (s *Store) sandboxTemplateBuilds(ctx context.Context, db sqlc.DBTX, accountID, name, ref string, max int) ([]SandboxTemplateBuild, error) {
	rows, err := s.q.ListSandboxTemplateBuilds(ctx, db, sqlc.ListSandboxTemplateBuildsParams{AccountID: accountID, Name: name, Ref: ref, MaxRows: int32(max)})
	if err != nil {
		return nil, fmt.Errorf("list sandbox template builds: %w", err)
	}
	out := make([]SandboxTemplateBuild, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxTemplateBuild{ID: r.ID, Status: r.Status, Error: r.Error, CreatedAt: r.CreatedAt.Time.UTC(),
			Available: r.Available, RootfsKey: r.RootfsKey, Tags: r.Tags,
			SandboxTemplateSpec: SandboxTemplateSpec{StartCmd: r.StartCmd, ReadyCmd: r.ReadyCmd, ReadyTimeoutSec: int(r.ReadyTimeoutS)}})
	}
	return out, nil
}

// SetSandboxTemplateTag has tag name buildID, which must be available, and
// keeps that build's layer. At max tags besides default a new one is refused.
func (s *Store) SetSandboxTemplateTag(ctx context.Context, accountID, name, tag, buildID string, max int) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin sandbox template tag: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	templateID, err := s.q.LockSandboxTemplate(ctx, tx, sqlc.LockSandboxTemplateParams{AccountID: accountID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock sandbox template: %w", err)
	}
	build, err := s.sandboxTemplateBuild(ctx, tx, accountID, name, buildID)
	if err != nil {
		return err
	}
	if !build.Available {
		return ErrSandboxTemplateBuildUnavailable
	}
	if err := s.q.RequireRetainedLayerArtifact(ctx, tx, build.RootfsKey); err != nil {
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) && dbErr.ConstraintName == "layer_artifact_retention_reference_fence" {
			return ErrSandboxTemplateBuildUnavailable
		}
		return fmt.Errorf("retain sandbox template build: %w", err)
	}
	n, err := s.q.UpsertSandboxTemplateTag(ctx, tx, sqlc.UpsertSandboxTemplateTagParams{TemplateID: templateID, Tag: tag, BuildID: build.ID, MaxTags: int32(max)})
	if err != nil {
		return fmt.Errorf("set sandbox template tag: %w", err)
	}
	if n == 0 {
		return ErrTemplateTagLimit
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit sandbox template tag: %w", err)
	}
	return nil
}

// DeleteSandboxTemplateTag removes a tag, or ErrTemplateVersionNotFound.
func (s *Store) DeleteSandboxTemplateTag(ctx context.Context, accountID, name, tag string) error {
	n, err := s.q.DeleteSandboxTemplateTag(ctx, s.pool, sqlc.DeleteSandboxTemplateTagParams{AccountID: accountID, Name: name, Tag: tag})
	if err != nil {
		return fmt.Errorf("delete sandbox template tag: %w", err)
	}
	if n == 0 {
		return ErrTemplateVersionNotFound
	}
	return nil
}
