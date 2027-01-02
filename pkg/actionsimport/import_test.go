package actionsimport_test

import (
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/actionsimport"
	"github.com/onebox-faas/faas/pkg/api"
)

func convert(t *testing.T, workflow, job string) actionsimport.Result {
	t.Helper()
	return convertWithSecrets(t, workflow, job, "")
}

func convertWithSecrets(t *testing.T, workflow, job, secrets string) actionsimport.Result {
	t.Helper()
	r, err := actionsimport.Convert([]byte(workflow), job, secrets)
	if err != nil {
		t.Fatal(err)
	}
	if prob := r.Spec.ValidateDefinition(); prob != nil {
		t.Fatalf("the definition is not valid: %+v", prob)
	}
	if r.Trigger != nil {
		trigger := *r.Trigger
		trigger.Repository = "acme/api"
		if prob := trigger.Validate(); prob != nil {
			t.Fatalf("the trigger is not valid: %+v", prob)
		}
	}
	return r
}

func hasNote(r actionsimport.Result, parts ...string) bool {
	return slices.ContainsFunc(r.Notes, func(note string) bool {
		return !slices.ContainsFunc(parts, func(part string) bool { return !strings.Contains(note, part) })
	})
}

const typical = `
name: CI
on:
  pull_request:
    branches: [main]
    paths: ['web/**', '!**/*.md']
  push:
    branches: [main, 'release/**']
    paths: ['web/**', '!**/*.md']
  schedule:
    - cron: '0 3 * * *'
    - cron: '0 4 * * 0'
  workflow_dispatch:
env:
  GREETING: it's $5
jobs:
  test:
    runs-on: ubuntu-latest
    timeout-minutes: 10
    strategy:
      fail-fast: false
      matrix:
        node-version: [20, 22]
        python: [3.10]
    defaults:
      run:
        working-directory: web
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-node@v4
        with: {node-version: '${{ matrix.node-version }}', cache: npm}
      - run: npm ci
      - name: Unit tests
        env:
          LABEL: node-${{ matrix.node-version }}
        run: |
          npm test
      - name: Unit tests
        if: always()
        shell: bash
        run: echo done
      - name: Publish
        if: github.ref == 'refs/heads/main'
        run: npm publish
      - name: Report
        run: |
          curl -H "Authorization: ${{ secrets.API_KEY }}" https://example.com
      - uses: codecov/codecov-action@v4
      - uses: actions/upload-artifact@v4
        with: {name: site, path: web/dist/}
`

func TestConvertTypicalWorkflow(t *testing.T) {
	r := convert(t, typical, "")
	if r.Job != "test" || r.Spec.TimeoutSeconds != 600 || !reflect.DeepEqual(r.Spec.Artifacts, []string{"web/dist"}) {
		t.Errorf("job %+v", r)
	}
	var names []string
	for _, s := range r.Spec.Steps {
		names = append(names, s.Name+"/"+s.If)
	}
	if want := []string{"set-up-node.js/", "npm-ci/", "unit-tests/", "unit-tests-2/always", "publish/"}; !reflect.DeepEqual(names, want) {
		t.Errorf("steps %v, want %v", names, want)
	}
	want := api.SandboxJobTrigger{BaseBranches: []string{"main"}, PushBranches: []string{"main"}, MergeResult: true,
		Matrix:   api.SandboxJobMatrix{"MATRIX_NODE_VERSION": {"20", "22"}, "MATRIX_PYTHON": {"3.10"}},
		Changes:  &api.SandboxChanges{Include: []string{"web/**"}, Exclude: []string{"**/*.md"}},
		Schedule: &api.SandboxJobSchedule{Cron: "0 3 * * *", Branch: "main"}}
	if r.Trigger == nil || !reflect.DeepEqual(*r.Trigger, want) {
		t.Errorf("trigger %+v, want %+v", r.Trigger, want)
	}
	for _, note := range [][]string{
		{"setup-node", "other than 22", "nodejs-wheel"}, {"npm cache"}, {"Hobby 5"}, {`"Report" is left out`, "secret API_KEY"},
		{"codecov", "left out"}, {`"release/**"`}, {`"0 4 * * 0"`}, {"default branch"},
	} {
		if !hasNote(r, note...) {
			t.Errorf("no note about %v in:\n%s", note, strings.Join(r.Notes, "\n"))
		}
	}
	if len(r.Notes) != 8 {
		t.Errorf("%d notes:\n%s", len(r.Notes), strings.Join(r.Notes, "\n"))
	}
}

// Every value must reach the command as GitHub would paste it, so the scripts
// run in a real shell.
func TestConvertedScriptsRun(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	for name, tc := range map[string]struct{ step, want string }{
		"bare":            {"run: echo v${{ matrix.v }}!", "v20!"},
		"double quotes":   {`run: echo "v${{ matrix.v }} it's"`, "v20 it's"},
		"single quotes":   {`run: echo 'v${{ matrix.v }} $HOME'`, "v20 $HOME"},
		"after a comment": {"run: |\n          # don't\n          echo 'a ${{ matrix.v }}'", "a 20"},
		"hash in a word":  {"run: echo a#'${{ matrix.v }}'", "a#20"},
		"escaped quote":   {`run: echo \'${{ matrix.v }}\'`, "'20'"},
		"fixed text":      {"run: echo '${{ runner.os }}'", "Linux"},
		"literal env":     {"run: echo \"$ODD\"", `it's $5 "x" \`},
		"step env":        {"env: {A: 'x $HOME ${{ matrix.v }}', ODD: mine}\n        run: echo \"$A $ODD\"", "x $HOME 20 mine"},
		"env expression":  {"run: echo \"${{ env.ODD }}\"", `it's $5 "x" \`},
		"own env again":   {"env: {ODD: '${{ env.ODD }}!'}\n        run: echo \"$ODD\"", `it's $5 "x" \!`},
		"env before own":  {"env: {A: '${{ env.ODD }}', ODD: mine}\n        run: echo \"$A\"", `it's $5 "x" \`},
		"matrix name":     {"env: {V: 'a${{ matrix.v }}'}\n        run: echo ${{ matrix.v }} $V", "20 a20"},
		"substitution":    {`run: echo "$(echo '${{ matrix.v }} a') it's '${{ matrix.v }}'"`, "20 a it's '20'"},
		"nested quotes":   {`run: echo "$(echo "b" '${{ matrix.v }}')" '${{ matrix.v }}'`, "b 20 20"},
		"backquotes":      {"run: echo \"`echo '${{ matrix.v }}'`\"", "20"},
		"comment inside":  {"run: |\n          echo $(\n            # don't\n            echo '${{ matrix.v }}'\n          )", "20"},
		"workspace":       {"working-directory: '${{ github.workspace }}'\n        run: echo in", "in"},
		"ci":              {"run: echo $CI", "true"},
		"stops on error":  {"run: |\n          echo a\n          false\n          echo b", "a"},
		"python":          {"shell: python\n        run: print('it''s')", "its"},
	} {
		t.Run(name, func(t *testing.T) {
			r := convert(t, "on: push\nenv:\n  ODD: 'it''s $5 \"x\" \\'\njobs:\n  a:\n    runs-on: ubuntu-latest\n    strategy: {matrix: {v: [20]}}\n    steps:\n      - "+tc.step+"\n", "")
			command := r.Spec.Steps[0].Command
			if command[0] != "bash" {
				t.Fatalf("command %q", command)
			}
			if name == "python" {
				if _, err := exec.LookPath("python3"); err != nil {
					t.Skip("no python3")
				}
			}
			cmd := exec.CommandContext(t.Context(), bash, command[1:]...)
			cmd.Env = append(cmd.Environ(), "MATRIX_V=20")
			out, _ := cmd.CombinedOutput()
			if got := strings.TrimSpace(string(out)); got != tc.want {
				t.Errorf("printed %q, want %q, from:\n%s", got, tc.want, command[len(command)-1])
			}
		})
	}
}

func TestConvertSteps(t *testing.T) {
	for name, tc := range map[string]struct{ step, note string }{
		"long script":          {"run: echo " + strings.Repeat("x", api.SandboxMCPCommandArgMaxBytes), "Move it to a file"},
		"unknown expression":   {"run: echo ${{ github.actor }}", "github.actor"},
		"unknown matrix value": {"run: echo ${{ matrix.other }}", "matrix.other"},
		"token":                {"env: {T: '${{ github.token }}'}\n        run: gh pr list", "GITHUB_TOKEN"},
		"here-document":        {"run: |\n          cat <<'X'\n          ${{ matrix.v }}\n          X", "here-document"},
		"other shell":          {"shell: pwsh\n        run: ls", "pwsh"},
		"python expression":    {"shell: python\n        run: print(${{ matrix.v }})", "Python"},
		"matrix name taken":    {"env: {MATRIX_V: x}\n        run: ls", "the matrix uses the name"},
		"artifact expression":  {"uses: actions/upload-artifact@v4\n        with: {path: 'out/${{ matrix.v }}'}", "uses an expression"},
		"cache expression":     {"uses: actions/cache@v4\n        with: {path: '${{ matrix.v }}/x', key: x}", "uses an expression"},
		"setup action":         {"uses: actions/setup-go@v5", "install it in a step"},
		"cache outside":        {"uses: actions/cache@v4\n        with: {path: ~/.npm, key: x}", "without this cache"},
		"file artifact":        {"uses: actions/upload-artifact@v4\n        with: {path: out.txt}", "whole directories"},
	} {
		t.Run(name, func(t *testing.T) {
			r := convert(t, "on: push\njobs:\n  a:\n    runs-on: ubuntu-latest\n    strategy: {matrix: {v: [20]}}\n    steps:\n      - run: 'true'\n      - "+tc.step+"\n", "a")
			if len(r.Spec.Steps) != 1 || !hasNote(r, "left out", tc.note) {
				t.Errorf("steps %+v, notes %q", r.Spec.Steps, r.Notes)
			}
		})
	}

	r := convert(t, `
on: push
jobs:
  a:
    runs-on: ubuntu-latest
    needs: lint
    services: {db: {image: postgres}}
    steps:
      - uses: actions/cache@v4
        with:
          path: node_modules
          key: ${{ runner.os }}-${{ matrix.v }}-${{ hashFiles('package-lock.json') }}
      - run: sudo apt-get install -y jq && echo x >> $GITHUB_ENV
        continue-on-error: true
        timeout-minutes: 2
`, "")
	if want := []api.SandboxJobCache{{Key: "Linux-matrix-${hashFiles(package-lock.json)}", Paths: []string{"node_modules"}}}; !reflect.DeepEqual(r.Spec.Cache, want) {
		t.Errorf("cache %+v, want %+v", r.Spec.Cache, want)
	}
	if len(r.Spec.Steps) != 1 || r.Spec.Steps[0].TimeoutSeconds != 120 {
		t.Errorf("steps %+v", r.Spec.Steps)
	}
	for _, note := range []string{"needs lint", "Service containers", "apk add", "now fails the job", "exact branch names"} {
		if !hasNote(r, note) {
			t.Errorf("no note about %s in %q", note, r.Notes)
		}
	}
	if r.Trigger != nil {
		t.Errorf("a push without a branch became the trigger %+v", r.Trigger)
	}
}

// A step must not run with an empty value in place of a secret or a matrix value.
func TestConvertedStepsNeverRunWithoutTheirValues(t *testing.T) {
	r := convert(t, `
on: workflow_dispatch
env: {TARGET: staging, REGION: eu}
jobs:
  a:
    env:
      TARGET: ${{ secrets.TARGET }}
      TOKEN: ${{ secrets.TOKEN }}
    strategy: {matrix: {path: [web, api]}}
    steps:
      - run: deploy --token $TOKEN
      - run: deploy "${TARGET}"
      - run: echo ${{ env.TARGET }}
      - run: echo $TARGET $REGION
        env: {TARGET: mine}
      - run: echo ran ${{ matrix.path }}
`, "")
	if len(r.Spec.Steps) != 2 || !hasNote(r, "Step 1 is left out", "secret TOKEN") || !hasNote(r, "Step 2 is left out", "secret TARGET") || !hasNote(r, "Step 3 is left out", "secret TARGET") {
		t.Fatalf("steps %+v, notes %q", r.Spec.Steps, r.Notes)
	}
	if !r.NeedsTrigger || !hasNote(r, "--matrix MATRIX_PATH=web,api") {
		t.Errorf("needs a trigger: %v, notes %q", r.NeedsTrigger, r.Notes)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	command := r.Spec.Steps[1].Command
	out, err := exec.CommandContext(t.Context(), bash, command[1:]...).CombinedOutput()
	if err == nil || strings.Contains(string(out), "ran") || !strings.Contains(string(out), "only a trigger sets the matrix values") {
		t.Errorf("without matrix values: %v, %s", err, out)
	}
}

func TestConvertTimeoutsAndDirectories(t *testing.T) {
	r := convert(t, `
on: workflow_dispatch
concurrency: ci
jobs:
  a:
    timeout-minutes: 10
    continue-on-error: true
    steps:
      - run: ls
        if: success() || failure()
        timeout-minutes: 20
      - uses: actions/cache@v4
        if: github.actor == 'x'
        with: {path: '${{ github.workspace }}/deps', key: k, restore-keys: k-}
      - uses: actions/upload-artifact@v4
        if: failure()
        with:
          path: |
            .next
            ${{ github.workspace }}/dist/
`, "")
	if len(r.Spec.Steps) != 1 || r.Spec.Steps[0].TimeoutSeconds != 0 || r.Spec.Steps[0].If != api.SandboxJobIfAlways || r.Spec.TimeoutSeconds != 600 {
		t.Errorf("spec %+v", r.Spec)
	}
	if !reflect.DeepEqual(r.Spec.Artifacts, []string{".next", "dist"}) || len(r.Spec.Cache) != 1 || !slices.Equal(r.Spec.Cache[0].Paths, []string{"deps"}) {
		t.Errorf("artifacts %q, cache %+v", r.Spec.Artifacts, r.Spec.Cache)
	}
	for _, note := range []string{"Hobby 5", "concurrency", "The job's continue-on-error", "restore-keys", "every run uses the cache", "saves the directory"} {
		if !hasNote(r, note) {
			t.Errorf("no note about %s in %q", note, r.Notes)
		}
	}
	r = convert(t, "on: workflow_dispatch\njobs: {a: {timeout-minutes: 360, steps: [{run: ls}]}}", "")
	if r.Spec.TimeoutSeconds != 0 || !hasNote(r, "more than any plan allows") {
		t.Errorf("timeout %d, notes %q", r.Spec.TimeoutSeconds, r.Notes)
	}
}

func TestConvertTrigger(t *testing.T) {
	const jobs = "\njobs: {a: {runs-on: ubuntu-latest, steps: [{run: make}]}}\n"
	for name, tc := range map[string]struct {
		on   string
		want *api.SandboxJobTrigger
		note string
	}{
		"list":                       {"on: [pull_request, release]", &api.SandboxJobTrigger{MergeResult: true}, "release"},
		"only patterns for the base": {"on: {pull_request: {branches: ['v*']}}", &api.SandboxJobTrigger{MergeResult: true}, "every branch"},
		"different paths": {"on: {pull_request: {paths: [a/**]}, push: {branches: [main]}}",
			&api.SandboxJobTrigger{MergeResult: true, PushBranches: []string{"main"}}, "different path filters"},
		"paths taken back in": {"on: {push: {branches: [main], paths: ['!a/**', 'a/b/**']}}",
			&api.SandboxJobTrigger{SkipPullRequests: true, PushBranches: []string{"main"}}, "every change"},
		"too often": {"on: {schedule: [{cron: '*/5 * * * *'}]}", nil, "at most 1 time an hour"},
		"tags":      {"on: {push: {tags: ['v*']}}", nil, "tags"},
		"manual":    {"on: workflow_dispatch", nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := convert(t, tc.on+jobs, "")
			if !reflect.DeepEqual(r.Trigger, tc.want) || tc.note != "" && !hasNote(r, tc.note) || tc.note == "" && len(r.Notes) > 0 {
				t.Errorf("trigger %+v, notes %q", r.Trigger, r.Notes)
			}
		})
	}
}

func TestConvertRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ workflow, job, want string }{
		"not yaml":          {"a: [", "", "read the workflow"},
		"no jobs":           {"on: push", "", "no jobs"},
		"several jobs":      {"jobs: {a: {}, b: {}}", "", "--all: a, b"},
		"unknown job":       {"jobs: {a: {}}", "b", `no job "b"`},
		"another workflow":  {"jobs: {a: {uses: ./x.yml}}", "", "import that file"},
		"windows":           {"jobs: {a: {runs-on: windows-latest, steps: [{run: dir}]}}", "", "only Linux"},
		"nothing left":      {"jobs: {a: {steps: [{uses: acme/x@v1}]}}", "", "acme/x@v1"},
		"too many steps":    {"jobs: {a: {steps: [" + strings.Repeat("{run: ls},", api.SandboxJobStepsMax+1) + "]}}", "", "holds 16"},
		"only on failure":   {"jobs: {a: {steps: [{run: ls, if: failure()}]}}", "", "no step"},
		"steps of one kind": {"jobs: {a: {steps: {run: x}}}", "", "read job a"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := actionsimport.Convert([]byte(tc.workflow), tc.job, ""); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
		})
	}
}
