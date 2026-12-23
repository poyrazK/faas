// adr: 20261218082208
package secretsync

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretimport"
	core "github.com/onebox-faas/faas/pkg/secretsync"
	"github.com/onebox-faas/faas/pkg/state"
)

// runTarget is where one run writes: an app scope, a project environment or
// a secret group. Every kind is read, limited, written and restarted through
// Host, so apid stays the only writer of each kind's rows.
type runTarget interface {
	// secrets lists the target's keys with their value fingerprints.
	secrets(ctx context.Context) ([]AppSecret, error)
	// overLimit refuses a plan whose new keys would pass the target's plan
	// limit (ADR §6, as import §5).
	overLimit(ctx context.Context, plan core.Plan, limits api.Limits) error
	// apply writes one run.
	apply(ctx context.Context, actor string, writes []secretimport.Pair, removes []string) error
	// restart requests the restart restart_on_change asks for.
	restart(ctx context.Context) error
}

// target resolves where sync writes, refusing one whose target is gone or
// changed owner.
func (r Runner) target(ctx context.Context, owner state.Account, sync state.SecretSync) (runTarget, error) {
	switch sync.TargetKind {
	case state.SecretSyncTargetApp:
		app, err := r.Host.Store().AppByID(ctx, sync.AppID)
		if err != nil || app.AccountID != sync.AccountID {
			return nil, &core.FetchError{Code: core.CodeSourceInvalid, Err: errors.New("the target app is gone")}
		}
		return appTarget{host: r.Host, owner: owner, app: app, scope: sync.Scope}, nil
	case state.SecretSyncTargetProjectEnvironment, state.SecretSyncTargetSecretGroup:
		return &sharedTarget{host: r.Host, owner: owner, sync: sync}, nil
	}
	return nil, &core.FetchError{Code: core.CodeSourceInvalid, Err: fmt.Errorf("unknown target kind %q", sync.TargetKind)}
}

type appTarget struct {
	host  Host
	owner state.Account
	app   state.App
	scope string
}

func (t appTarget) secrets(ctx context.Context) ([]AppSecret, error) {
	return t.host.AppSecrets(ctx, t.app, t.scope)
}

// overLimit counts the app's secrets over every scope, as SecretCountMax does.
func (t appTarget) overLimit(ctx context.Context, plan core.Plan, limits api.Limits) error {
	if plan.NewKeys() <= 0 {
		return nil
	}
	n, err := t.host.CountAppSecrets(ctx, t.app)
	if err != nil {
		return fmt.Errorf("count secrets: %w", err)
	}
	if n+plan.NewKeys() > limits.SecretCountMax {
		return &core.FetchError{Code: core.CodeTargetLimit, Err: fmt.Errorf("the run would put %s at %d secrets; the %s plan allows %d", t.app.Slug, n+plan.NewKeys(), limits.Plan, limits.SecretCountMax)}
	}
	return nil
}

func (t appTarget) apply(ctx context.Context, actor string, writes []secretimport.Pair, removes []string) error {
	return t.host.ApplyApp(ctx, AppChange{Owner: t.owner, App: t.app, Scope: t.scope, Actor: actor, Writes: writes, Removes: removes})
}

func (t appTarget) restart(ctx context.Context) error {
	return t.host.RestartApp(ctx, t.owner, t.app, t.scope)
}

// sharedTarget is a project environment or a secret group. Its key count and
// limit come with the listing, so overLimit reads the last listing.
type sharedTarget struct {
	host  Host
	owner state.Account
	sync  state.SecretSync
	last  SharedSecrets
}

func (t *sharedTarget) secrets(ctx context.Context) ([]AppSecret, error) {
	got, err := t.host.SharedSecrets(ctx, t.owner, t.sync)
	if err != nil {
		return nil, err
	}
	t.last = got
	return got.Secrets, nil
}

func (t *sharedTarget) overLimit(_ context.Context, plan core.Plan, _ api.Limits) error {
	if plan.NewKeys() <= 0 || t.last.Max <= 0 {
		return nil
	}
	if n := len(t.last.Secrets) + plan.NewKeys(); n > t.last.Max {
		return &core.FetchError{Code: core.CodeTargetLimit, Err: fmt.Errorf("the run would put %s at %d keys; the plan allows %d", t.last.Label, n, t.last.Max)}
	}
	return nil
}

func (t *sharedTarget) apply(ctx context.Context, actor string, writes []secretimport.Pair, removes []string) error {
	return t.host.ApplyShared(ctx, SharedChange{Owner: t.owner, Sync: t.sync, Actor: actor, Writes: writes, Removes: removes})
}

func (t *sharedTarget) restart(ctx context.Context) error {
	return t.host.RestartShared(ctx, t.owner, t.sync)
}
