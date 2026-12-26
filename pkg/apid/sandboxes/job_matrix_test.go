// adr: 20261223224611
package sandboxes_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
)

func TestMatrixRunStartsItsCombination(t *testing.T) {
	f := newPullRequestTest(t)
	f.s.trigger.Matrix, f.s.run.Matrix = api.SandboxJobMatrix{"NODE": {"20", "22"}}, "NODE=22"
	f.step(t, "start")
	job := f.jobs.job
	if job.Request.Matrix != "NODE=22" || !strings.HasSuffix(job.Request.Concurrency.Group, " NODE=22") ||
		!reflect.DeepEqual(job.View().Matrix, map[string]string{"NODE": "22"}) {
		t.Fatalf("job request %+v", job.Request)
	}
	other := job
	other.Request.Matrix = "NODE=20"
	if sandboxes.JobCacheDigest(&job, "deps", "deps", "") == sandboxes.JobCacheDigest(&other, "deps", "deps", "") {
		t.Fatal("two combinations share a cache")
	}
	for _, gone := range []api.SandboxJobMatrix{nil, {"NODE": {"20"}}} {
		f = newPullRequestTest(t)
		f.s.trigger.Matrix, f.s.run.Matrix = gone, "NODE=22"
		f.step(t, "finish cancelled trigger_removed")
	}
}

func TestMatrixValuesReachTheCommand(t *testing.T) {
	f := newStepFixture(t)
	f.submit(t)
	f.jobs.job.Request.Matrix = "NODE=22,SHARD=1"
	f.finish(t)
	if !reflect.DeepEqual(f.env, map[string]string{"NODE": "22", "SHARD": "1"}) {
		t.Fatalf("command environment %v", f.env)
	}
}
