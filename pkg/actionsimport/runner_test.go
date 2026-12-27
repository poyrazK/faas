// adr: 20261223224611
package actionsimport_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/actionsimport"
)

// runSteps runs every converted step as a sandbox does: each in a new process,
// in one directory, until one fails.
func runSteps(t *testing.T, r actionsimport.Result, env ...string) (string, error) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	// t.TempDir has the test's name in its path, and some hold shell syntax.
	dir, err := os.MkdirTemp("", "runner")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	var all strings.Builder
	for _, s := range r.Spec.Steps {
		script := s.Command[len(s.Command)-1]
		// The path is fixed in a sandbox, where a job is alone.
		script = strings.ReplaceAll(script, "/tmp/runner", filepath.Join(dir, "runner"))
		cmd := exec.CommandContext(t.Context(), s.Command[0], append(append([]string{}, s.Command[1:len(s.Command)-1]...), script)...)
		cmd.Dir = dir
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}, env...)
		out, err := cmd.CombinedOutput()
		all.Write(out)
		if err != nil {
			return all.String(), err
		}
	}
	return all.String(), nil
}

func TestStepsPassValuesOn(t *testing.T) {
	r := convert(t, `
on: workflow_dispatch
env: {KEEP: job, CHANGED: job}
jobs:
  a:
    steps:
      - id: plan-it
        run: |
          echo "tag-name=v1 = 'x' \$HOME" >> $GITHUB_OUTPUT
          {
            echo 'body<<END'
            echo 'one'
            echo ''
            echo 'k=v'
            echo 'END'
            echo 'after=yes'
          } >> "$GITHUB_OUTPUT"
          echo CHANGED=file >> $GITHUB_ENV
          echo NEW=new >> $GITHUB_ENV
          mkdir -p tools && printf '#!/bin/sh\necho tool ran\n' > tools/mytool && chmod +x tools/mytool
          echo "$PWD/tools" >> $GITHUB_PATH
          echo temp > $RUNNER_TEMP/note
      - run: |
          echo "[${{ steps.plan-it.outputs.tag-name }}]"
          echo "[${{ steps.plan-it.outputs.body }}] ${{ steps.plan-it.outputs.after }} [${{ steps.plan-it.outputs.missing }}]"
          mytool
          cat "${{ runner.temp }}/note"
      - env: {CHANGED: "${{ env.CHANGED }}+step", LABEL: "${{ steps.plan-it.outputs.after }}/${{ env.NEW }}"}
        run: echo "$KEEP $CHANGED $LABEL ${{ env.NEW }} ${{ env.LABEL }}"
      - run: echo "$KEEP $CHANGED ${{ env.CHANGED }}"
        shell: sh
`, "")
	if len(r.Spec.Steps) != 4 || len(r.Notes) != 0 {
		t.Fatalf("steps %d, notes %q", len(r.Spec.Steps), r.Notes)
	}
	out, err := runSteps(t, r)
	want := "[v1 = 'x' $HOME]\n[one\n\nk=v] yes []\ntool ran\ntemp\njob file+step yes/new new yes/new\njob file file\n"
	if err != nil || out != want {
		t.Errorf("printed %q, %v; want %q", out, err, want)
	}
}

func TestConditions(t *testing.T) {
	env := []string{"GITHUB_REF=refs/heads/main", "GITHUB_REF_NAME=main", "GITHUB_EVENT_NAME=push", "GITHUB_REPOSITORY=Acme/api", "MATRIX_V=20",
		"GITHUB_SHA=abc"}
	for condition, want := range map[string]bool{
		"github.ref == 'refs/heads/main'":                                  true,
		"${{ github.ref == 'refs/heads/Main' }}":                           true,
		"github.ref != 'refs/heads/main'":                                  false,
		"github.event_name == 'push' && github.ref == 'refs/heads/main'":   true,
		"github.event_name == 'pull_request' || github.ref_name == 'main'": true,
		"github.event_name != 'push' || github.ref != 'refs/heads/main'":   false,
		"!(github.event_name == 'push')":                                   false,
		"success() && startsWith(github.ref, 'refs/heads/')":               true,
		"startsWith(github.ref, 'refs/tags/')":                             false,
		"endsWith(github.repository, '/API')":                              true,
		"contains(github.ref, '*')":                                        false,
		"github.event.pull_request.draft != true":                          true,
		"matrix.v == 20": true,
		"matrix.v == '20' && (github.sha == 'x' || github.sha == 'abc')":     true,
		"always() && steps.s.outputs.run == 'true'":                          true,
		"steps.s.outputs.run":                                                true,
		"steps.s.outputs.nothing":                                            false,
		"steps.s.outputs.nothing != ''":                                      false,
		"steps.s.outputs.nothing == ''":                                      true,
		"env.MODE == 'it''s' && runner.os == 'linux'":                        true,
		"${{ !cancelled() && github.ref == 'refs/heads/main' && env.MODE }}": true,
	} {
		t.Run(condition, func(t *testing.T) {
			r := convert(t, `
on: push
env: {MODE: "it's"}
jobs:
  a:
    strategy: {matrix: {v: [20]}}
    steps:
      - {id: s, run: echo run=True >> $GITHUB_OUTPUT}
      - if: >-
          `+condition+`
        run: echo ran
`, "")
			if len(r.Spec.Steps) != 2 {
				t.Fatalf("notes %q", r.Notes)
			}
			if always := strings.Contains(condition, "always()") || strings.Contains(condition, "cancelled()"); always != (r.Spec.Steps[1].If == "always") {
				t.Errorf("if %q", r.Spec.Steps[1].If)
			}
			out, err := runSteps(t, r, env...)
			if err != nil || (out == "ran\n") != want || !want && !strings.HasPrefix(out, "Skipped: ") {
				t.Errorf("printed %q, %v, from:\n%s", out, err, r.Spec.Steps[1].Command)
			}
		})
	}
}

func TestConditionsThatStayUnsupported(t *testing.T) {
	for condition, reason := range map[string]string{
		"github.event.action == 'opened'":        "github.event.action",
		"steps.gone.outcome == 'success'":        "steps.gone.outcome",
		"steps.gone.outputs.x == 'y'":            "not converted",
		"always() || github.ref == 'x'":          "it calls always",
		"failure() && always()":                  "two status checks",
		"contains(github.ref, 'a') == true":      "result of a test",
		"env.MODE == true":                       "with true",
		"matrix.v == 3.10":                       "with 3.10",
		"'a' == 1":                               "two types",
		"github.ref ==":                          "is not supported",
		"github.ref = 'a'":                       "is not supported",
		"fromJSON('1') == 1":                     "result of a test",
		"${{ github.ref == 'a' }} && github.sha": "is not supported",
		"secrets.KEY != ''":                      "secret KEY",
		"false":                                  "never true",
		"github.event.pull_request.draft":        "never true",
	} {
		t.Run(condition, func(t *testing.T) {
			r := convert(t, `
on: push
env: {MODE: x}
jobs:
  a:
    strategy: {matrix: {v: [20]}}
    steps:
      - run: "true"
      - if: >-
          `+condition+`
        run: echo ran
`, "")
			if len(r.Spec.Steps) != 1 || !hasNote(r, "Step 2 is left out", reason) {
				t.Errorf("steps %d, notes %q", len(r.Spec.Steps), r.Notes)
			}
		})
	}
}

func TestJobCondition(t *testing.T) {
	const jobs = `
on: push
jobs:
  a:
    if: CONDITION
    steps:
      - run: echo one
      - {run: echo two, if: always()}
      - {run: echo three, if: github.sha == 'abc'}
      - uses: actions/upload-artifact@v4
        with: {path: "dist/my site"}
`
	r := convert(t, strings.Replace(jobs, "CONDITION", "github.ref == 'refs/heads/main'", 1), "")
	for ref, want := range map[string]string{"main": "one\ntwo\nthree\n", "next": strings.Repeat("Skipped: the condition of this step is false.\n", 3)} {
		if out, err := runSteps(t, r, "GITHUB_REF=refs/heads/"+ref, "GITHUB_SHA=abc"); err != nil || out != want {
			t.Errorf("on %s: %q, %v", ref, out, err)
		}
	}
	if !strings.Contains(r.Spec.Steps[0].Command[3], "mkdir -p -- 'dist/my site'") {
		t.Errorf("a skipped job has no directory to save:\n%s", r.Spec.Steps[0].Command[3])
	}
	// A run by hand does not know its branch, so it stops with the reason.
	if out, err := runSteps(t, r, "GITHUB_SHA=abc"); err == nil || !strings.Contains(out, "--ref refs/heads/BRANCH") {
		t.Errorf("without a ref: %q, %v", out, err)
	}

	r = convert(t, strings.Replace(jobs, "CONDITION", "needs.x.outputs.y == 'z'", 1), "")
	if len(r.Spec.Steps) != 3 || !hasNote(r, "the job always runs", "needs.x.outputs.y") {
		t.Errorf("notes %q", r.Notes)
	}
	if _, err := actionsimport.Convert([]byte(strings.Replace(jobs, "CONDITION", "false", 1)), ""); err == nil || !strings.Contains(err.Error(), "never runs") {
		t.Errorf("a job that never runs: %v", err)
	}
}

func TestStepsAfterOneThatIsLeftOut(t *testing.T) {
	r := convert(t, `
on: push
jobs:
  a:
    steps:
      - id: login
        run: |
          echo "TOKEN=${{ secrets.T }}" >> $GITHUB_ENV
          echo ok=1 >> $GITHUB_OUTPUT
      - run: deploy $TOKEN
      - run: echo ${{ steps.login.outputs.ok }}
      - run: git diff --name-only && echo x >> $GITHUB_STEP_SUMMARY && echo $RUNNER_TOOL_CACHE
      - env: {A: "${{ env.B }}", B: "${{ env.A }}"}
        run: "true"
`, "")
	if len(r.Spec.Steps) != 1 {
		t.Errorf("steps %+v", r.Spec.Steps)
	}
	for _, note := range [][]string{
		{"Step 2 is left out", "TOKEN", `Step 1 sets it`}, {"Step 3 is left out", "step login"},
		{"without its Git history"}, {"summary"}, {"RUNNER_TOOL_CACHE, which a sandbox does not set"}, {"Step 5 is left out"},
	} {
		if !hasNote(r, note...) {
			t.Errorf("no note about %v in %q", note, r.Notes)
		}
	}
}
