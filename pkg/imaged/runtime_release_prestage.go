package imaged

// adr: 736

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// runtimeReleaseLocks lets one goroutine at a time stage a runtime release
// input (runtime, architecture, source ref, guest-init and layout). Different
// inputs stage under their own private keys, so they never wait for each
// other: a node22 deploy does not wait while python312 is pulled.
type runtimeReleaseLocks struct {
	mu    sync.Mutex
	locks map[string]*runtimeReleaseLock
}

type runtimeReleaseLock struct {
	slot  chan struct{}
	users int
}

// lock waits for input's lock until ctx ends, and returns its release.
func (l *runtimeReleaseLocks) lock(ctx context.Context, input string) (func(), error) {
	l.mu.Lock()
	if l.locks == nil {
		l.locks = make(map[string]*runtimeReleaseLock)
	}
	e := l.locks[input]
	if e == nil {
		e = &runtimeReleaseLock{slot: make(chan struct{}, 1)}
		l.locks[input] = e
	}
	e.users++
	l.mu.Unlock()
	leave := func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if e.users--; e.users == 0 {
			delete(l.locks, input)
		}
	}
	select {
	case e.slot <- struct{}{}:
		return func() { <-e.slot; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

// PrestageRuntimeReleases publishes, one at a time, the runtime release this
// imaged's refs and guest-init select for every function runtime that has been
// deployed before, and fills this node's cache with the ones another node
// published. Every platform release has its own guest-init, so without this
// the first function deploy of each runtime after a rollout builds the base
// inline: on bhs-3 the first python312 deploy after rc.418 took almost seven
// minutes.
//
// It runs beside a serving imaged and never decides anything: a failure is
// logged, and the deploy that needs the release stages it as before. A runtime
// nobody has deployed stays lazy, because published releases are never
// garbage-collected.
func (h *Handler) PrestageRuntimeReleases(ctx context.Context, arch string, envLookup func(string) string) {
	releases, ok := h.store.(state.RuntimeReleaseStore)
	if !ok || !h.runtimeBaseStagingEnabled {
		return
	}
	if envLookup == nil {
		envLookup = os.Getenv
	}
	for _, runtime := range api.FunctionRuntimes {
		if api.FunctionBaseRuntime(runtime) != runtime {
			continue // binary has no base of its own
		}
		started := time.Now()
		staged, err := h.prestageRuntimeRelease(ctx, releases, runtime, arch, envLookup)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			h.log.Warn("imaged: runtime release pre-stage failed; the first deploy that needs it stages it",
				"runtime", runtime, "duration_ms", time.Since(started).Milliseconds(), "err", err)
		case staged:
			h.log.Info("imaged: runtime release ready before its first deploy",
				"runtime", runtime, "duration_ms", time.Since(started).Milliseconds())
		}
	}
}

// prestageRuntimeRelease reports false for a runtime nobody has deployed.
func (h *Handler) prestageRuntimeRelease(ctx context.Context, releases state.RuntimeReleaseStore, runtime, arch string, envLookup func(string) string) (bool, error) {
	published, err := releases.ListRuntimeReleases(ctx, runtime, arch)
	if errors.Is(err, state.ErrNotFound) || (err == nil && len(published) == 0) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("list runtime releases: %w", err)
	}
	// The ref builderd records for a build of this runtime.
	ref, err := ResolveDeployBaseRef(runtime, envLookup)
	if err != nil {
		return false, err
	}
	if _, err := h.ensureRuntimeRelease(ctx, releases, runtime, arch, ref); err != nil {
		return false, err
	}
	return true, nil
}
