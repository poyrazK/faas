package imaged

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Runner base staging runs while the app layer is built. Its result reaches
// whoever waits for it, and a deploy that gives up (its layer build failed,
// its context is cancelled) does not stop it: the base is node-wide.
func TestStageRuntimeBaseAsync(t *testing.T) {
	stageErr := errors.New("stage failed")
	for _, tc := range []struct {
		name    string
		runtime string
		result  error
		cancel  bool
		want    error
		staged  bool
	}{
		{name: "no runtime stages nothing", runtime: "", want: nil, staged: false},
		{name: "success", runtime: "node22", want: nil, staged: true},
		{name: "staging error reaches the wait", runtime: "node22", result: stageErr, want: stageErr, staged: true},
		{name: "cancelled request does not stop staging", runtime: "node22", cancel: true, want: nil, staged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			release := make(chan struct{})
			staged := false
			var stagedCtxErr error
			wait := stageRuntimeBaseAsync(ctx, tc.runtime, func(ctx context.Context) error {
				<-release
				staged = true
				stagedCtxErr = ctx.Err()
				return tc.result
			})
			if tc.cancel {
				cancel()
			}
			close(release)
			if err := wait(); !errors.Is(err, tc.want) {
				t.Fatalf("wait = %v, want %v", err, tc.want)
			}
			if err := wait(); !errors.Is(err, tc.want) {
				t.Fatalf("second wait = %v, want the same result", err)
			}
			if staged != tc.staged || stagedCtxErr != nil {
				t.Fatalf("staged = %v (ctx err %v), want staged=%v with a live context", staged, stagedCtxErr, tc.staged)
			}
		})
	}
	t.Run("returns before staging ends", func(t *testing.T) {
		release := make(chan struct{})
		defer close(release)
		start := time.Now()
		_ = stageRuntimeBaseAsync(t.Context(), "node22", func(context.Context) error {
			<-release
			return nil
		})
		if time.Since(start) > time.Second {
			t.Fatal("stageRuntimeBaseAsync blocked on the staging")
		}
	})
}
