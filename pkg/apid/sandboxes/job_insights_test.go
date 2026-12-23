package sandboxes_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type insightsFixture struct {
	*sandboxJobFixtureStore
	filter  api.SandboxJobListParams
	account string
	prior   []api.SandboxJob
}

func (s *insightsFixture) ListSandboxJobs(_ context.Context, owner string, p api.SandboxJobListParams) (api.SandboxJobList, error) {
	s.account, s.filter = owner, p
	return api.SandboxJobList{Items: s.prior}, nil
}

func TestSandboxJobResourceRecommendations(t *testing.T) {
	f := newStepFixture(t)
	store := &insightsFixture{sandboxJobFixtureStore: f.jobs}
	f.h.Jobs = store
	f.submit(t)
	f.jobs.job.Request.Definition = &api.SandboxJobDefinitionRef{Name: "ci", Revision: 3}
	f.jobs.job.Request.AdmittedRAMMB = 2048
	done := f.finish(t)
	f.jobs.job.Progress.Memory = &api.SandboxJobMemoryUsage{Final: true, Samples: 3, ExpectedSamples: 3, PeakPrivateMB: 500}
	f.jobs.job.Progress.Cache = []agentstore.SandboxJobCacheProgress{{Result: api.SandboxJobCacheResult{Path: "cold", Status: api.SandboxJobCacheMiss}}, {Result: api.SandboxJobCacheResult{Path: "warm", Status: api.SandboxJobCacheMiss}}}
	read := func() *api.SandboxJobRecommendations {
		t.Helper()
		result, err := f.client.GetSandboxJobInsights(t.Context(), done.ID)
		if err != nil {
			t.Fatal(err)
		}
		return result.Recommendations
	}
	for i := range 5 {
		prior := done
		prior.ID = string(rune('a' + i))
		prior.UpdatedAt = done.CreatedAt.Add(-time.Minute)
		prior.Usage = &api.SandboxJobUsage{CommandMS: 16001, Memory: &api.SandboxJobMemoryUsage{Final: true, PeakPrivateMB: 400, Samples: 2, ExpectedSamples: 2}}
		prior.Cache = []api.SandboxJobCacheResult{{Path: "cold", Status: api.SandboxJobCacheMiss}, {Path: "warm", Status: api.SandboxJobCacheMiss}}
		if i == 0 {
			prior.Cache[1].Status = api.SandboxJobCacheHit
		}
		if read() != nil {
			t.Fatal("insufficient history produced advice")
		}
		store.prior = append(store.prior, prior)
	}
	advice := read()
	if advice == nil || advice.RAMMB != 1024 || advice.TimeoutSeconds != 21 || advice.ReservedMBMillisSaved != 1024*16001 || len(advice.ColdCachePaths) != 1 || advice.ColdCachePaths[0] != "cold" {
		t.Fatalf("recommendations %+v", advice)
	}
	f.jobs.job.Progress.Memory.Final = false
	f.jobs.job.Request.Steps[1].TimeoutSeconds = 25
	if advice = read(); advice == nil || advice.RAMMB != 0 || advice.ReservedMBMillisSaved != 0 || advice.TimeoutSeconds != 25 {
		t.Fatalf("incomplete data or timeout cap %+v", advice)
	}
	store.prior[0].RAMMB = 512
	if read() != nil {
		t.Fatal("counted a different VM size")
	}
}

func TestSandboxJobInsights(t *testing.T) {
	f := newStepFixture(t)
	store := &insightsFixture{sandboxJobFixtureStore: f.jobs}
	f.h.Jobs = store
	ctx := t.Context()
	job := f.submit(t)
	if _, err := f.client.GetSandboxJobInsights(ctx, job.ID); err == nil {
		t.Fatal("accepted inline, running job")
	}
	ref := &api.SandboxJobDefinitionRef{Name: "ci", Revision: 2}
	f.jobs.job.Request.Definition = ref
	f.h.Store = &jobMeterFixture{f.store}
	done := f.finish(t)
	// Complete memory samples are required for a comparison.
	f.jobs.job.Progress.Memory.ExpectedSamples = 4
	for i, ms := range []int64{3000, 2000, 4000, 50000} {
		p := done
		p.ID = string(rune('a' + i))
		p.UpdatedAt = done.CreatedAt.Add(-time.Minute)
		p.Steps = []api.SandboxJobStepResult{{Name: "test", Attempts: 1 + i%2, DurationMS: 800, State: api.SandboxJobSucceeded}}
		p.Usage = &api.SandboxJobUsage{CommandMS: ms, Memory: &api.SandboxJobMemoryUsage{Final: i != 3, PeakPrivateMB: 80, Samples: 5, ExpectedSamples: 5}}
		p.Cache = []api.SandboxJobCacheResult{{Status: api.SandboxJobCacheHit}, {Status: api.SandboxJobCacheMiss}}
		store.prior = append(store.prior, p)
	}
	wrong := store.prior[0]
	wrong.TemplateBuildID = "different"
	store.prior = append(store.prior, wrong, done)
	result, err := f.client.GetSandboxJobInsights(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if store.account != account || store.filter.Revision != 2 || store.filter.Definition != "ci" || store.filter.Before != job.ID || store.filter.State != api.SandboxJobSucceeded || store.filter.Limit != api.SandboxJobHistoryWindow {
		t.Fatalf("history scope %+v", store.filter)
	}
	if result.ComparableRuns != 4 || result.CommandMS.Median == nil || *result.CommandMS.Median != 3500 || result.CommandMS.Regression == nil || !*result.CommandMS.Regression || result.PeakPrivateMB.Samples != 3 || result.PeakPrivateMB.Regression == nil || !*result.PeakPrivateMB.Regression {
		t.Fatalf("baseline %+v", result)
	}
	if len(result.Steps) != 3 || result.Steps[1].RecoveredRuns != 2 || result.Steps[1].DurationMS.Regression == nil || *result.Steps[1].DurationMS.Regression || result.Cache.Hits != 4 || result.Cache.Misses != 4 {
		t.Fatalf("steps and cache %+v", result)
	}
	store.prior = store.prior[:2]
	f.jobs.job.Progress.Memory.Final = false
	result, err = f.client.GetSandboxJobInsights(ctx, job.ID)
	if err != nil || result.CommandMS.Regression != nil || result.PeakPrivateMB.Current != nil || result.PeakPrivateMB.Regression != nil {
		t.Fatalf("missing data %+v %v", result, err)
	}
}

func TestSandboxJobQueueAdmissionAndMissingOutputs(t *testing.T) {
	f := newStepFixture(t)
	f.request.Concurrency = &api.SandboxJobConcurrency{Group: "ci", Policy: "latest_only"}
	f.request.OutputFile = "result.json"
	f.request.Assertions = []api.SandboxJobAssertion{{Field: "coverage", Operator: "gte", Value: []byte("80")}}
	if _, err := f.client.CreateSandboxJob(t.Context(), "key", f.request); err == nil || len(f.store.sessions) != 0 {
		t.Fatal("queue admitted before rollout")
	}
	f.h.JobQueue = true
	f.submit(t)
	done := f.finish(t)
	if done.State != api.SandboxJobSucceeded || done.Quality == nil || done.Quality.Passed || len(done.Quality.Failures) != 1 || done.Quality.Failures[0].Reason != "output_unavailable" {
		t.Fatalf("missing file %+v", done)
	}
}
