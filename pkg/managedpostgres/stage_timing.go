package managedpostgres

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// StageTimes collects how long each provider step of one operation took, so
// the operation can log where its time went (environment branch bindings,
// 2026-11-29: a branch's binding took ~1.2 s and nothing said which step).
// Stage names are fixed strings; never put customer data in them.
type StageTimes struct {
	mu     sync.Mutex
	stages []stageTime
}

type stageTime struct {
	name     string
	duration time.Duration
}

type stageTimesKey struct{}

// WithStageTimes returns a context whose provider steps record into times.
func WithStageTimes(ctx context.Context) (context.Context, *StageTimes) {
	times := &StageTimes{}
	return context.WithValue(ctx, stageTimesKey{}, times), times
}

// TimeStage records the time since start under name, when the context
// collects stage times. Use it as `defer managedpostgres.TimeStage(ctx, "x", time.Now())`.
func TimeStage(ctx context.Context, name string, start time.Time) {
	times, ok := ctx.Value(stageTimesKey{}).(*StageTimes)
	if !ok || times == nil {
		return
	}
	elapsed := time.Since(start)
	times.mu.Lock()
	times.stages = append(times.stages, stageTime{name: name, duration: elapsed})
	times.mu.Unlock()
}

// LogAttrs returns each stage as a `<name>_ms` attribute, in the order the
// stages finished. A repeated stage adds up.
func (t *StageTimes) LogAttrs() []any {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	totals := map[string]time.Duration{}
	var order []string
	for _, s := range t.stages {
		if _, seen := totals[s.name]; !seen {
			order = append(order, s.name)
		}
		totals[s.name] += s.duration
	}
	attrs := make([]any, 0, 2*len(order))
	for _, name := range order {
		attrs = append(attrs, name+"_ms", totals[name].Milliseconds())
	}
	return attrs
}

// logRestorePass logs where one provision pass of a restore spent its time:
// the provider's own steps (the Neon adapter records its API calls, the
// point mapping and the lineage proof) and the service's. A branch copy's
// readiness waits on these passes (2026-12-01: ~3.9 s, ~1.5-2 s of it after
// Neon's own operations had finished, with nothing saying where).
func logRestorePass(ctx context.Context, database *Database, observed *ObservedDatabase, started time.Time, times *StageTimes) {
	attrs := append([]any{"database_id", database.ID, "status", string(observed.Status),
		"total_ms", time.Since(started).Milliseconds()}, times.LogAttrs()...)
	slog.InfoContext(ctx, "managed postgres restore pass", attrs...)
}
