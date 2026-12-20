package imaged

import "context"

// stagedRuntimeBaseKey carries, through one image preparation attempt, the
// runner base the attempt's layer build already staged.
type stagedRuntimeBaseKey struct{}

type stagedRuntimeBase struct{ runtime string }

// withStagedRuntimeBase starts an image preparation attempt's record of the
// runner base its layer build staged. The record lives only in this context:
// an attempt resumed after a crash or restart does not rebuild the layer, has
// no record, and stages the base as before.
func withStagedRuntimeBase(ctx context.Context) context.Context {
	return context.WithValue(ctx, stagedRuntimeBaseKey{}, &stagedRuntimeBase{})
}

// noteStagedRuntimeBase records that this attempt's layer build staged the
// runner base runtime and joined it before the deployment was stamped with
// it.
func noteStagedRuntimeBase(ctx context.Context, runtime string) {
	if r, ok := ctx.Value(stagedRuntimeBaseKey{}).(*stagedRuntimeBase); ok && r != nil {
		r.runtime = runtime
	}
}

// runtimeBaseStagedThisAttempt reports whether this attempt's layer build
// already staged runtime. The scan step then skips staging it a second time:
// a reused base costs about 0.4–0.7 s each to finish, and a Node layer's
// node24 base plus its parent put about 1 s on every source deploy's
// critical path (prod, 2026-12-20).
func runtimeBaseStagedThisAttempt(ctx context.Context, runtime string) bool {
	r, ok := ctx.Value(stagedRuntimeBaseKey{}).(*stagedRuntimeBase)
	return ok && r != nil && runtime != "" && r.runtime == runtime
}
