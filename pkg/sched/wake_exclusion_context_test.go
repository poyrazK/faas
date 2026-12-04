package sched_test

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/sched"
)

func TestWakeExclusionRecorderSharedThroughDerivedContexts(t *testing.T) {
	rec := &sched.WakeExclusionRecorder{}
	ctx := sched.WithWakeExclusionRecorder(context.Background(), rec)
	if rec.AnyStartupOOM() || rec.AnySnapshotGrace() {
		t.Fatal("empty recorder reports an exclusion")
	}
	// The gateway's wake leader runs on a detached copy of the request
	// context; it must still reach the request's recorder.
	sched.NoteStartupOOM(context.WithoutCancel(ctx), "i-1")
	sched.NoteSnapshotGrace(context.WithoutCancel(ctx), "i-2")
	sched.NoteStartupOOM(ctx, "")
	sched.NoteSnapshotGrace(ctx, "")
	if !rec.HasStartupOOM("i-1") || !rec.AnyStartupOOM() {
		t.Fatal("startup OOM noted through a derived context is missing")
	}
	if !rec.HasSnapshotGrace("i-2") || !rec.AnySnapshotGrace() {
		t.Fatal("snapshot grace noted through a derived context is missing")
	}
	// Each reason keeps its own instances.
	if rec.HasStartupOOM("i-2") || rec.HasSnapshotGrace("i-1") || rec.HasStartupOOM("") {
		t.Fatal("instance reported under the wrong reason")
	}
	// No recorder: a no-op, and a nil recorder reports nothing.
	sched.NoteStartupOOM(context.Background(), "i-1")
	var none *sched.WakeExclusionRecorder
	if none.HasStartupOOM("i-1") || none.AnyStartupOOM() || none.HasSnapshotGrace("i-2") || none.AnySnapshotGrace() {
		t.Fatal("nil recorder reported an instance")
	}
}
