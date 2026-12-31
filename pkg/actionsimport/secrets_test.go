// adr: 20261223224611
package actionsimport_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/actionsimport"
	"github.com/onebox-faas/faas/pkg/api"
)

const deployWorkflow = `
on:
  pull_request: {branches: [main], paths: ['docs/**']}
  push: {branches: [main], paths: ['web/**']}
env:
  TOKEN: ${{ secrets.deploy_token }}
jobs:
  a:
    steps:
      - uses: actions/cache@v4
        with: {path: node_modules, key: all}
      - run: echo '[${{ secrets.PATH }}]' "[$TOKEN]" "[${{ env.TOKEN }}]"
      - {run: echo has a token, if: env.TOKEN != ''}
      - env: {URL: "https://${{ secrets['USER'] }}@example.com"}
        run: echo "$URL"
      - run: gh release create ${{ secrets.GITHUB_TOKEN }}
      - run: gh release list ${{ github.token }}
      - run: echo ${{ secrets.UNUSED || 'none' }}
      - {run: echo clash, env: {JOB_SECRET_USER: me}}
`

func TestConvertKeepsStepsWithSecrets(t *testing.T) {
	r := convertWithSecrets(t, deployWorkflow, "", "shop/ci")
	want := []api.SandboxJobSecretRef{
		{Env: "JOB_SECRET_DEPLOY_TOKEN", Reference: "shop/ci/DEPLOY_TOKEN"},
		{Env: "JOB_SECRET_PATH", Reference: "shop/ci/PATH"},
		{Env: "JOB_SECRET_USER", Reference: "shop/ci/USER"},
	}
	if len(r.Spec.Steps) != 3 || !reflect.DeepEqual(r.Spec.Secrets, want) || r.Spec.Cache != nil {
		t.Fatalf("definition %+v, notes %q", r.Spec, r.Notes)
	}
	trigger := api.SandboxJobTrigger{PushBranches: []string{"main"}, SkipPullRequests: true, AllowSecrets: true, Changes: &api.SandboxChanges{Include: []string{"web/**"}}}
	if r.Trigger == nil || r.Trigger.MergeResult || !r.Trigger.AllowSecrets || !r.Trigger.SkipPullRequests || len(r.Trigger.BaseBranches) != 0 ||
		!reflect.DeepEqual(r.Trigger.PushBranches, trigger.PushBranches) || r.Trigger.Changes == nil || !reflect.DeepEqual(r.Trigger.Changes.Include, trigger.Changes.Include) {
		t.Errorf("trigger %+v", r.Trigger)
	}
	for _, note := range [][]string{
		{"Step 5 is left out", "GITHUB_TOKEN"}, {"Step 6 is left out", "GITHUB_TOKEN"}, {"Step 7 is left out", "plain name"},
		{"Step 8 is left out", "JOB_SECRET_USER"}, {"cache is left out"}, {"Every step can read", "DEPLOY_TOKEN, PATH, USER"}, {"Pull requests do not start"},
	} {
		if !hasNote(r, note...) {
			t.Errorf("no note about %v in %q", note, r.Notes)
		}
	}
	env := []string{"JOB_SECRET_DEPLOY_TOKEN=a $b", "JOB_SECRET_PATH=it's", "JOB_SECRET_USER=me"}
	out, err := runSteps(t, r, env...)
	if err != nil || out != "[it's] [a $b] [a $b]\nhas a token\nhttps://me@example.com\n" {
		t.Errorf("printed %q, %v", out, err)
	}
	if out, err := runSteps(t, r, env[1:]...); err == nil || !strings.Contains(out, "no such secret") {
		t.Errorf("ran without a secret: %q, %v", out, err)
	}
}

func TestConvertWithSecretsLeavesOtherJobsAlone(t *testing.T) {
	const plain = "on: pull_request\njobs: {a: {steps: [{run: make}, {run: 'x ${{ secrets.A }}', if: 'false'}]}}"
	r := convertWithSecrets(t, plain, "", "shop/ci")
	if r.Spec.Secrets != nil || r.Trigger == nil || r.Trigger.AllowSecrets || r.Trigger.SkipPullRequests {
		t.Errorf("definition %+v, trigger %+v", r.Spec, r.Trigger)
	}
}

func TestConvertRefusesSecretsItCannotPlace(t *testing.T) {
	var many strings.Builder
	many.WriteString("on: push\njobs:\n  a:\n    steps:\n")
	for i := range api.SandboxJobSecretMaxBindings + 1 {
		fmt.Fprintf(&many, "      - run: echo ${{ secrets.S%d }}\n", i)
	}
	if _, err := actionsimport.Convert([]byte(many.String()), "", "shop/ci"); err == nil || !strings.Contains(err.Error(), "uses 9 secrets") {
		t.Errorf("nine secrets: %v", err)
	}
	for _, place := range []string{"shop", "shop/production", "shop/ci/KEY", "/ci"} {
		if _, err := actionsimport.Convert([]byte(deployWorkflow), "", place); err == nil || !strings.Contains(err.Error(), "PROJECT/ENVIRONMENT") {
			t.Errorf("%s: %v", place, err)
		}
	}
}

func TestConvertNotesWhatADeployJobLoses(t *testing.T) {
	const deploy = "on: push\njobs: {a: {environment: ENV, steps: [{run: 'deploy ${{ secrets.A }}'}]}}"
	for _, environment := range []string{"production", "{name: production, url: https://example.com}"} {
		r := convertWithSecrets(t, strings.Replace(deploy, "ENV", environment, 1), "", "shop/ci")
		if r.Trigger != nil || !hasNote(r, "GitHub environment", "approvals") || !hasNote(r, "--no-pull-requests", "--allow-secrets") {
			t.Errorf("trigger %+v, notes %q", r.Trigger, r.Notes)
		}
	}
}

// Names, conditions and files that real workflows combine with secrets.
func TestConvertedSecretsBehaveAsOnGitHub(t *testing.T) {
	r := convertWithSecrets(t, `
on: {push: {branches: [main]}, pull_request: {}}
env: {SLACK: "${{ secrets.SLACK }}"}
jobs:
  a:
    steps:
      - {run: 'echo "key $SECRET_KEY"', env: {SECRET_KEY: "${{ secrets.KEY }}"}}
      - {run: 'echo "same $JOB_SECRET_KEY"', env: {JOB_SECRET_KEY: "${{ secrets.KEY }}"}}
      - run: |
          echo "SECRET_KEY=file" >> $GITHUB_ENV
          echo "JOB_SECRET_KEY=file" >> $GITHUB_ENV
      - run: echo "$SECRET_KEY ${{ secrets.KEY }}"
      - {name: Notify, run: 'echo "sent to $SLACK"', if: env.SLACK != ''}
      - {name: Comment, run: echo comment, if: github.event_name == 'pull_request'}
      - {name: Other, run: echo other, if: github.event_name != 'pull_request'}
`, "", "shop/ci")
	if len(r.Spec.Steps) != 7 || len(r.Spec.Secrets) != 2 || !hasNote(r, "is optional") {
		t.Fatalf("definition %+v, notes %q", r.Spec, r.Notes)
	}
	if !hasNote(r, "never true", `: Step "Comment"`) || hasNote(r, "never true", "Other") {
		t.Errorf("notes %q", r.Notes)
	}
	env := []string{"JOB_SECRET_KEY=k", "GITHUB_EVENT_NAME=push"}
	const skipped = "Skipped: the condition of this step is false.\n"
	out, err := runSteps(t, r, env...)
	if err != nil || out != "key k\nsame k\nfile k\n"+skipped+skipped+"other\n" {
		t.Errorf("without the optional secret: %q, %v", out, err)
	}
	out, err = runSteps(t, r, append(env, "JOB_SECRET_SLACK=s")...)
	if err != nil || !strings.Contains(out, "sent to s\n") {
		t.Errorf("with the optional secret: %q, %v", out, err)
	}
}
