package issues

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// ADR-20261215205834: one runtime issue per app and kind, across
// deployments, instances and observed numbers.
func TestRuntimeGroupingIsOneIssuePerKind(t *testing.T) {
	now := time.Now().UTC()
	runtime := func(kind, message string) api.IssueEvent {
		return api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, SourceKind: "runtime", GroupingStrategy: RuntimeStrategy,
			ExceptionType: kind, Message: message}
	}
	normalize := func(in api.IssueEvent) (string, string) {
		t.Helper()
		out, fp, title, err := Normalize(in, now, api.PlanPro.IssueLimits())
		if err != nil {
			t.Fatalf("Normalize(%s): %v", in.ExceptionType, err)
		}
		if got := GroupingVersionFor(out); got != RuntimeGroupingVersion {
			t.Fatalf("grouping version = %d, want %d", got, RuntimeGroupingVersion)
		}
		return fp, title
	}
	oom, title := normalize(runtime(RuntimeOutOfMemory, "the app used 530 MB of its 512 MB plan"))
	if title != "Out of memory: the app used 530 MB of its 512 MB plan" {
		t.Fatalf("OOM title = %q", title)
	}
	if again, _ := normalize(runtime(RuntimeOutOfMemory, "the app used 900 MB of its 1024 MB plan")); again != oom {
		t.Fatal("two OOM kills with different numbers opened two issues")
	}
	titles := map[string]string{
		RuntimeBootFailed:     "The release failed to boot",
		RuntimeLivenessFailed: "The app stopped answering and was restarted",
		RuntimeRestartLoop:    "The app restarted 3 times in 5 minutes and was stopped",
	}
	seen := map[string]string{oom: RuntimeOutOfMemory}
	for kind, want := range titles {
		fp, got := normalize(runtime(kind, ""))
		if got != want {
			t.Fatalf("%s title = %q, want %q", kind, got, want)
		}
		if other, dup := seen[fp]; dup {
			t.Fatalf("%s grouped with %s", kind, other)
		}
		seen[fp] = kind
	}

	in := runtime(RuntimeBootFailed, "")
	_, fp, _, _ := Normalize(in, now, api.PlanPro.IssueLimits())
	explanation := ExplainGrouping(in, RuntimeGroupingVersion, fp)
	if explanation == nil || explanation.Strategy != RuntimeStrategy || explanation.Basis != "runtime-kind" {
		t.Fatalf("explanation = %+v", explanation)
	}
}

func TestRuntimeGroupingRefusesOtherShapes(t *testing.T) {
	now := time.Now().UTC()
	for name, in := range map[string]api.IssueEvent{
		"exception source": {SourceKind: "exception", ExceptionType: RuntimeOutOfMemory},
		"unknown kind":     {SourceKind: "runtime", ExceptionType: "TypeError"},
	} {
		in.EventID, in.OccurredAt, in.GroupingStrategy = uuid.NewString(), now, RuntimeStrategy
		if _, _, _, err := Normalize(in, now, api.PlanPro.IssueLimits()); err == nil {
			t.Fatalf("%s: runtime-v1 accepted", name)
		}
	}
}
