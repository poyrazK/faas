// adr: 20261223224611
package actionsimport_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/actionsimport"
	"github.com/onebox-faas/faas/pkg/api"
)

const appID = "0b8f5d3e-4c5a-4c57-9a65-0f3f4c6f2f11"

var target = actionsimport.Target{Name: "ci", Repository: "acme/api", AppID: appID, Secrets: "acme/ci"}

func convertAll(t *testing.T, workflow string) actionsimport.Workflow {
	t.Helper()
	w, err := actionsimport.ConvertAll([]byte(workflow), target)
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range w.Jobs {
		if prob := job.Spec.ValidateDefinition(); prob != nil {
			t.Fatalf("%s is not valid: %+v", job.Name, prob)
		}
		if prob := api.ValidateSandboxJobDefinitionRef(job.Name, 0); prob != nil {
			t.Fatalf("name %q: %+v", job.Name, prob)
		}
	}
	triggers := []*api.SandboxJobTrigger{}
	for _, job := range w.Jobs {
		triggers = append(triggers, job.Trigger)
	}
	for _, p := range w.Pipelines {
		triggers = append(triggers, p.Trigger)
	}
	for _, trigger := range triggers {
		if trigger == nil {
			continue
		}
		probe := *trigger
		probe.Repository = "acme/api"
		if prob := probe.Validate(); prob != nil {
			t.Fatalf("trigger %+v is not valid: %+v", probe, prob)
		}
	}
	return w
}

func jobNames(w actionsimport.Workflow) []string {
	var names []string
	for _, job := range w.Jobs {
		names = append(names, job.Name)
	}
	return names
}

func TestConvertAllOnPullRequests(t *testing.T) {
	w := convertAll(t, `
on: pull_request
jobs:
  test: {steps: [{run: make test}]}
  e2e: {needs: test, steps: [{run: make e2e}]}
`)
	p := w.Pipelines[0]
	if p.Trigger == nil || p.Trigger.SkipPullRequests || p.Trigger.MergeResult || !strings.Contains(strings.Join(p.Notes, "\n"), "merged into the base branch") {
		t.Errorf("trigger %+v, notes %q", p.Trigger, p.Notes)
	}
}

// GitHub skips a job when it skipped one that the job needs.
func TestConvertAllSkipsWhatASkippedJobHolds(t *testing.T) {
	w := convertAll(t, `
on: [pull_request, push]
jobs:
  build: {if: "github.event_name == 'push'", steps: [{run: echo build}]}
  deploy: {needs: build, if: "github.ref == 'refs/heads/main'", steps: [{run: echo deploy}]}
  smoke: {needs: deploy, steps: [{run: echo smoke}]}
  report: {needs: smoke, if: always(), steps: [{run: echo report}]}
  publish: {needs: report, steps: [{run: echo publish}]}
`)
	for _, tc := range []struct{ event, ref, want string }{
		{"pull_request", "refs/pull/1/head", "report"},
		{"push", "refs/heads/dev", "build report"},
		{"push", "refs/heads/main", "build deploy smoke report publish"},
	} {
		var ran []string
		for _, job := range w.Jobs {
			out, err := runSteps(t, job.Result, "GITHUB_EVENT_NAME="+tc.event, "GITHUB_REF="+tc.ref)
			if err != nil {
				t.Fatalf("%s: %v\n%s", job.Name, err, out)
			}
			if !strings.Contains(out, "Skipped") {
				ran = append(ran, strings.TrimSpace(out))
			}
		}
		if got := strings.Join(ran, " "); got != tc.want {
			t.Errorf("%s of %s ran %q, want %q", tc.event, tc.ref, got, tc.want)
		}
	}
}

// A deploy must not follow a test that lost a step.
func TestConvertAllStopsAfterALostTest(t *testing.T) {
	workflow := `
on: pull_request
jobs:
  test:
    strategy: {matrix: {v: "${{ fromJSON(inputs.v) }}"}}
    steps:
      - run: echo start
      - {name: The real test, run: "make test V=${{ matrix.v }}"}
      - {if: "false", run: echo never}
      - uses: codecov/codecov-action@v4
`
	w := convertAll(t, workflow+"  deploy: {needs: test, steps: [{run: echo deploy}]}\n")
	out, err := runSteps(t, w.Jobs[0].Result)
	if err == nil || len(w.Jobs[0].Spec.Steps) != 2 || !strings.Contains(out, `Step "The real test" was not converted`) {
		t.Errorf("steps %d, %v:\n%s", len(w.Jobs[0].Spec.Steps), err, out)
	}
	if !strings.Contains(strings.Join(w.Jobs[0].Notes, "\n"), "A step that fails stands in its place") {
		t.Errorf("notes %q", w.Jobs[0].Notes)
	}
	// Nothing waits for it here, so its note is enough.
	if out, err := runSteps(t, convertAll(t, workflow).Jobs[0].Result); err != nil || out != "start\n" {
		t.Errorf("alone: %v:\n%s", err, out)
	}
}

// The last job of a pipeline is often the deploy. It must not go on without
// its own check.
func TestConvertAllStopsADeployWithoutItsCheck(t *testing.T) {
	w := convertAll(t, `
on: push
jobs:
  test: {steps: [{run: echo test}]}
  deploy: {needs: test, steps: [{run: "./check ${{ needs.test.outputs.v }}"}, {run: echo deploy}]}
`)
	if out, err := runSteps(t, w.Jobs[1].Result); err == nil || strings.Contains(out, "deploy\n") {
		t.Errorf("%v:\n%s", err, out)
	}
}

// Only the job that has nothing to run is left out, and not the workflow.
func TestConvertAllLeavesOutAJobWithOnlyAFailureStep(t *testing.T) {
	w := convertAll(t, `
on: push
jobs:
  test: {steps: [{run: "echo ${{ toJSON(github) }}"}, {if: failure(), run: echo notify}]}
  windows: {needs: test, runs-on: windows-latest, steps: [{run: echo windows}]}
  lint: {steps: [{run: echo lint}]}
`)
	if len(w.Jobs) != 1 || w.Jobs[0].Job != "lint" {
		t.Errorf("jobs %+v", w.Jobs)
	}
}

// A tool that is not installed has no note about where it comes from.
func TestConvertAllNotesALostToolOnce(t *testing.T) {
	w := convertAll(t, `
on: push
jobs:
  test:
    strategy: {matrix: {include: [{v: 24}]}}
    steps:
      - {uses: actions/setup-node@v4, with: {node-version: "${{ matrix.v }}"}}
      - {uses: actions/setup-python@v5, with: {python-version: "${{ matrix.v }}"}}
      - run: echo test
  deploy: {needs: test, steps: [{run: echo deploy}]}
`)
	notes := strings.Join(w.Jobs[0].Notes, "\n")
	if strings.Count(notes, "A step that fails stands in its place") != 2 || strings.Contains(notes, "nodejs-wheel") {
		t.Errorf("notes %q", w.Jobs[0].Notes)
	}
}

func TestConvertAllMakesAPipeline(t *testing.T) {
	w := convertAll(t, `
on: {push: {branches: [main]}}
jobs:
  deploy:
    needs: [Unit_Test, lint]
    steps:
      - run: ./deploy ${{ secrets.TOKEN }}
  lint:
    steps: [{run: make lint}]
  Unit_Test:
    needs: lint
    strategy: {matrix: {node: [20, 22.x]}}
    steps:
      - run: echo "node ${{ matrix.node }}"
  docs:
    steps: [{run: make docs}]
`)
	if want := []string{"ci-lint", "ci-unit-test-20", "ci-unit-test-22-x", "ci-deploy", "ci-docs"}; !reflect.DeepEqual(jobNames(w), want) {
		t.Fatalf("jobs %v, want %v", jobNames(w), want)
	}
	if len(w.Pipelines) != 1 {
		t.Fatalf("pipelines %+v", w.Pipelines)
	}
	p := w.Pipelines[0]
	want := api.SandboxJobTrigger{PushBranches: []string{"main"}, SkipPullRequests: true, AllowSecrets: true, Workflow: "ci"}
	if p.Name != "ci" || !reflect.DeepEqual(p.Stages, jobNames(w)[:4]) || p.Trigger == nil || !reflect.DeepEqual(*p.Trigger, want) {
		t.Errorf("pipeline %+v, trigger %+v", p, p.Trigger)
	}
	binding := api.SandboxJobWorkflowBinding{AppID: appID, Repository: "acme/api", Ref: "main"}
	for _, job := range w.Jobs[:4] {
		if job.Spec.Workflow == nil || *job.Spec.Workflow != binding || job.Trigger != nil || job.NeedsTrigger {
			t.Errorf("stage %s: %+v %+v", job.Name, job.Spec.Workflow, job.Trigger)
		}
	}
	if docs := w.Jobs[4]; docs.Spec.Workflow != nil || docs.Trigger == nil || docs.Trigger.AllowSecrets || docs.Trigger.Workflow != "" {
		t.Errorf("a job that nothing needs: %+v %+v", docs.Spec.Workflow, docs.Trigger)
	}
	// The values of the matrix are fixed in each stage.
	for i, want := range map[int]string{1: "node 20\n", 2: "node 22.x\n"} {
		if out, err := runSteps(t, w.Jobs[i].Result); err != nil || out != want {
			t.Errorf("%s printed %q, %v", w.Jobs[i].Name, out, err)
		}
	}
}

func TestConvertAllLeavesOut(t *testing.T) {
	for name, tc := range map[string]struct {
		workflow string
		jobs     []string
		note     string
	}{
		"what needs a job that is left out": {`
  build: {runs-on: windows-latest, steps: [{run: make}]}
  test: {needs: build, steps: [{run: make test}]}
  deploy: {needs: test, steps: [{run: make deploy}]}
  lint: {steps: [{run: make lint}]}`, []string{"ci-lint"}, "Job deploy is left out: it needs the job test"},
		"a deploy whose condition is not known": {`
  test: {steps: [{run: make test}]}
  deploy: {needs: test, if: "needs.test.outputs.go == 'yes'", steps: [{run: make deploy}]}`, []string{"ci-test"}, "Job deploy is left out"},
		"what only the job that is left out connected": {`
  lint: {steps: [{run: make lint}]}
  test: {steps: [{run: make test}]}
  deploy: {needs: [lint, test], runs-on: macos-latest, steps: [{run: make deploy}]}`, []string{"ci-lint", "ci-test"}, "Job deploy is left out"},
		"a job after a failure": {`
  test: {steps: [{run: make test}]}
  report: {needs: test, if: failure(), steps: [{run: make report}]}`, []string{"ci-test"}, "Job report is left out: it runs only after a failure"},
		"another workflow": {`
  test: {steps: [{run: make test}]}
  shared: {uses: ./.github/workflows/x.yml}`, []string{"ci-test"}, "Job shared is left out"},
	} {
		t.Run(name, func(t *testing.T) {
			w := convertAll(t, "on: pull_request\njobs:"+tc.workflow)
			if len(w.Pipelines) != 0 || !reflect.DeepEqual(jobNames(w), tc.jobs) || !strings.Contains(strings.Join(w.Notes, "\n"), tc.note) {
				t.Errorf("jobs %v, notes %q", jobNames(w), w.Notes)
			}
		})
	}
}

func TestConvertAllSharesNotesAndNames(t *testing.T) {
	w := convertAll(t, `
on: {release: {}, pull_request: {}}
jobs:
  a-b: {steps: [{run: make a}]}
  a_b: {steps: [{run: make b}, {uses: acme/scan@v1}]}
`)
	if want := []string{"ci-a-b", "ci-a-b-2"}; !reflect.DeepEqual(jobNames(w), want) {
		t.Errorf("jobs %v", jobNames(w))
	}
	if len(w.Notes) != 1 || !strings.Contains(w.Notes[0], "event release") || len(w.Jobs[0].Notes) != 0 || len(w.Jobs[1].Notes) != 1 {
		t.Errorf("notes %q, %q, %q", w.Notes, w.Jobs[0].Notes, w.Jobs[1].Notes)
	}
	if len(w.Pipelines) != 0 {
		t.Errorf("pipelines %+v", w.Pipelines)
	}
}

func TestConvertAllNotesAMatrixOnce(t *testing.T) {
	w := convertAll(t, `
on: pull_request
jobs:
  a: {strategy: {matrix: {v: [1, 2, 3]}}, steps: [{uses: acme/scan@v1}, {run: "echo ${{ matrix.v }}"}]}
  b: {needs: a, steps: [{run: make}]}
`)
	if notes := w.Jobs[0].Notes; len(notes) != 2 || !strings.Contains(notes[1], "ci-a-2, ci-a-3") || len(w.Jobs[1].Notes)+len(w.Jobs[2].Notes) != 0 {
		t.Errorf("notes %q, %q, %q", notes, w.Jobs[1].Notes, w.Jobs[2].Notes)
	}
}

func TestConvertAllRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ jobs, want string }{
		"no such job":     {"\n  a: {needs: b, steps: [{run: make}]}", "a needs b"},
		"circle":          {"\n  a: {needs: b, steps: [{run: make}]}\n  b: {needs: a, steps: [{run: make}]}", "circle"},
		"nothing to run":  {"\n  a: {runs-on: macos-latest, steps: [{run: make}]}", "no job that a sandbox can run"},
		"no jobs":         {" {}", "no jobs"},
		"too many stages": {"\n  a: {strategy: {matrix: {x: [1,2,3,4], y: [1,2,3,4]}}, steps: [{run: make}]}\n  b: {needs: a, steps: [{run: make}]}", "17 stages"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := actionsimport.ConvertAll([]byte("on: push\njobs:"+tc.jobs), target)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
		})
	}
	needs := "on: push\njobs:\n  a: {steps: [{run: make}]}\n  b: {needs: a, steps: [{run: make}]}"
	if _, err := actionsimport.ConvertAll([]byte(needs), actionsimport.Target{Name: "ci"}); !errors.Is(err, actionsimport.ErrNeedsApp) {
		t.Errorf("without an app: %v", err)
	}
}
