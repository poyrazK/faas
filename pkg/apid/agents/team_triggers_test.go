package agents_test

// ADR-20261229103500 §4, against migrated Postgres: a schedule, a pull request
// or a webhook starts a released team.
import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	headCommit  = "0123456789abcdef0123456789abcdef01234567"
	nightlyTeam = "gregale.team.notes.schedule"
	prTeam      = "gregale.team.notes.github"
)

// event is a trigger of the notes team, seen after the fixture's start.
func (f *teamFixture) event(workflow, overlap string, after time.Duration) agentstore.TeamTrigger {
	return agentstore.TeamTrigger{Workflow: workflow, RunID: uuid.NewString(), At: f.now.Add(after), Overlap: overlap,
		AccountID: callbackAccount, OrgID: missionOrg, AppID: eventApp, App: "my-api", Team: "notes"}
}

func (f *teamFixture) pullRequest(number int64, overlap string, after time.Duration) agentstore.TeamTrigger {
	e := f.event(prTeam, overlap, after)
	e.GitHub, e.Commit, e.Untrusted = &agentstore.GitHubTarget{Repository: "acme/app", Number: number}, headCommit, true
	return e
}

func (f *teamFixture) trigger(t *testing.T, e agentstore.TeamTrigger) agentstore.TeamTriggered {
	t.Helper()
	out, err := f.store.TriggerTeam(t.Context(), e, time.Now().UTC().Truncate(time.Microsecond))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *teamFixture) starts(t *testing.T, e agentstore.TeamTrigger, replaced ...string) string {
	t.Helper()
	out := f.trigger(t, e)
	if out.MissionID == "" || out.Skipped != "" || strings.Join(out.Replaced, " ") != strings.Join(replaced, " ") {
		t.Fatalf("triggered %+v, want a mission that replaced %v", out, replaced)
	}
	return out.MissionID
}

func (f *teamFixture) skips(t *testing.T, e agentstore.TeamTrigger, why string) {
	t.Helper()
	if out := f.trigger(t, e); out.Skipped != why || out.MissionID != "" {
		t.Fatalf("triggered %+v, want skipped: %s", out, why)
	}
}

func TestTeamTriggerOverlap(t *testing.T) {
	f := newTeamFixture(t)
	f.skips(t, f.event(nightlyTeam, "skip", 0), agentstore.TeamSkippedAbsent)
	f.deploy(t, teamYAML)

	// A mission somebody started by hand is not the schedule's.
	f.begin(t, owner)
	first := f.event(nightlyTeam, "skip", 0)
	nightly := f.starts(t, first)
	if again := f.starts(t, first); again != nightly {
		t.Fatal("one workflow run started two missions")
	}
	f.skips(t, f.event(nightlyTeam, "skip", time.Hour), agentstore.TeamSkippedOpen)
	f.starts(t, f.event(nightlyTeam+"-2", "skip", time.Hour))
	f.starts(t, f.event(nightlyTeam, "allow", time.Hour))
	f.sql(t, `UPDATE agent_missions SET state='cancelled', finished_at=now()`)
	f.starts(t, f.event(nightlyTeam, "skip", 2*time.Hour))

	// A new commit replaces the mission of its own pull request only.
	seven := f.starts(t, f.pullRequest(7, "replace", 0))
	eight := f.starts(t, f.pullRequest(8, "replace", 0))
	newer := f.starts(t, f.pullRequest(7, "replace", time.Minute), seven)
	f.skips(t, f.pullRequest(7, "replace", time.Second), agentstore.TeamSkippedNewer)
	for id, want := range map[string]string{seven: "cancelled", eight: "open", newer: "open"} {
		f.mission = id
		if got := f.current(t).State; got != want {
			t.Errorf("mission %s is %s, want %s", id, got, want)
		}
	}
	f.skips(t, f.pullRequest(8, "skip", time.Hour), agentstore.TeamSkippedOpen)
	f.starts(t, f.pullRequest(8, "allow", time.Hour))
}

func TestTeamTriggerOpenMissionsLimit(t *testing.T) {
	f := newTeamFixture(t)
	f.deploy(t, teamYAML)
	for i := range api.AgentTeamMissionsOpenMax {
		f.starts(t, f.pullRequest(int64(i+1), "replace", 0))
	}
	var limit *agentstore.LimitError
	if _, err := f.store.TriggerTeam(t.Context(), f.pullRequest(99, "replace", 0), time.Now()); !errors.As(err, &limit) || limit.Observed != api.AgentTeamMissionsOpenMax {
		t.Fatalf("one more: %v", err)
	}
	// Replacing one of them needs no room.
	if out := f.trigger(t, f.pullRequest(1, "replace", time.Minute)); len(out.Replaced) != 1 {
		t.Fatalf("replace at the limit: %+v", out)
	}
}

// A pull request's team works on its commit: every run has the checkout, and
// the files of its task next to it.
func TestTeamOfAPullRequest(t *testing.T) {
	f := newTeamFixture(t)
	f.withFiles(t)
	f.h.RunWorkspacesEnabled = func(state.Account) bool { return true }
	f.sql(t, `INSERT INTO github_installations (account_id, installation_id, default_branch, sealed_install_token, token_expires_at, audit_github_login)
	 VALUES ($1, 7, 'main', '\x01', now() + interval '1 hour', 'acme')`, callbackAccount)
	f.deploy(t, teamYAML)
	f.mission = f.starts(t, f.pullRequest(7, "replace", 0))
	m := f.current(t)
	if m.Title != "notes: acme/app#7" || m.Team == nil || m.Team.Trigger != api.AgentTriggerGitHub || m.Team.PullRequest == nil ||
		*m.Team.PullRequest != (api.AgentTeamPullRequest{Repository: "acme/app", Number: 7, Commit: headCommit}) {
		t.Fatalf("mission %+v, team %+v", m, m.Team)
	}
	checkout := func(run string, files bool) {
		t.Helper()
		var repository, commit, github string
		var source bool
		if err := f.pool.QueryRow(t.Context(), `SELECT coalesce(checkout_repository,''), coalesce(checkout_commit,''), coalesce(github_repository||'#'||github_number,''), source_sha256 IS NOT NULL
		 FROM agent_runs WHERE id=$1`, run).Scan(&repository, &commit, &github, &source); err != nil {
			t.Fatal(err)
		}
		if repository != "acme/app" || commit != headCommit || github != "acme/app#7" || source != files {
			t.Fatalf("run has %s@%s, %s, files %v", repository, commit, github, source)
		}
	}
	lead := f.next(t, "lead")[0]
	checkout(lead.id, false)
	if !lead.untrusted || !strings.Contains(lead.prompt, "pull request #7 of acme/app") || !strings.Contains(lead.prompt, headCommit) {
		t.Fatalf("lead's run: %+v", lead)
	}
	f.end(t, lead, `{"tasks":[]}`)
	write := f.next(t, "writer")[0]
	f.outputs(t, write.id, `{"text":"draft"}`, map[string]string{"fix.patch": "+1"})

	check := f.next(t, "reviewer")[0]
	checkout(check.id, true)
	if got := f.source(t); got["mission/files/2/fix.patch"] != "+1" {
		t.Fatalf("files: %v", got)
	}
	if !strings.Contains(check.prompt, `"/input/files/2/fix.patch"`) || strings.Contains(check.prompt, "/input/repo/files") {
		t.Fatalf("check's prompt: %s", check.prompt)
	}
	// Its answered question starts it again with the same commit and files.
	f.end(t, check, `{"needs_input":"Which branch?"}`)
	f.next(t)
	f.as(t, "", 3, "answer", 200)
	again := f.next(t, "reviewer")[0]
	checkout(again.id, true)
	if !strings.Contains(again.prompt, `"/input/files/2/fix.patch"`) {
		t.Fatalf("prompt after the answer: %s", again.prompt)
	}
}

func TestTeamWebhookTriggerDeploy(t *testing.T) {
	f := newTeamFixture(t)
	yaml := strings.Replace(teamYAML, "    budget_usd: 5\n", "    budget_usd: 5\n    triggers: [{webhook: crm}]\n", 1)
	acct := state.Account{ID: callbackAccount, Plan: api.PlanPro}
	_, prob := f.h.ResolveTeams(t.Context(), acct, eventApp, teamBuckets, manifestWithPrompt(t, yaml))
	if prob == nil || prob.Status != 422 || !strings.Contains(prob.Detail, "crm") {
		t.Fatalf("deployed without its endpoint: %+v", prob)
	}
	f.sql(t, `INSERT INTO inbound_webhook_endpoints(app_id, account_id, name, provider, token_hash, signing_secret_sealed)
	 VALUES ($1,$2,'crm','generic',sha256('t'),'\x01')`, eventApp, callbackAccount)
	f.deploy(t, yaml)
	teams, err := f.store.ReleasedTeams(t.Context(), eventApp)
	if err != nil || len(teams) != 1 || len(teams[0].Definition.Triggers) != 1 {
		t.Fatalf("teams %+v %v", teams, err)
	}
	if source := teams[0].Definition.Triggers[0].Workflow.Trigger.Source; source == api.AgentWebhookSourcePending || source == "" {
		t.Fatalf("the endpoint was not looked up: %q", source)
	}
}

// A webhook's event can be larger than a prompt may be. Runs then get it as a
// file, next to the repository's files or the checkout.
func TestTeamOfALargeEvent(t *testing.T) {
	f := newTeamFixture(t)
	f.withFiles(t)
	f.sql(t, `INSERT INTO github_installations (account_id, installation_id, default_branch, sealed_install_token, token_expires_at, audit_github_login)
	 VALUES ($1, 7, 'main', '\x01', now() + interval '1 hour', 'acme')`, callbackAccount)
	f.deploy(t, teamYAML)
	inputs := func(size int) json.RawMessage {
		return json.RawMessage(`{"data":"` + strings.Repeat("x", size-len(`{"data":""}`)) + `"}`)
	}
	run := func(e agentstore.TeamTrigger, size int) teamRun {
		t.Helper()
		e.Inputs = inputs(size)
		f.mission = f.starts(t, e)
		r := f.next(t, "lead")[0]
		f.sql(t, `UPDATE agent_runs SET state='cancelled', finished_at=now() WHERE id=$1`, r.id)
		f.sql(t, `UPDATE agent_missions SET state='cancelled', finished_at=now() WHERE id=$1`, f.mission)
		return r
	}
	webhook := func() agentstore.TeamTrigger { return f.event("gregale.team.notes.webhook", "allow", 0) }
	if r := run(webhook(), api.AgentTeamInputsMaxBytes); strings.Contains(r.prompt, "inputs_file") || !strings.Contains(r.prompt, "xxxx") {
		t.Fatal("inputs that fit are not in the prompt")
	}
	for name, tc := range map[string]struct {
		event agentstore.TeamTrigger
		path  string
	}{
		"webhook":      {webhook(), "/input/repo/files/team-inputs.json"},
		"pull request": {f.pullRequest(7, "allow", 0), "/input/files/team-inputs.json"},
	} {
		r := run(tc.event, api.AgentRunInputsMaxBytes)
		if strings.Contains(r.prompt, "xxxx") || !strings.Contains(r.prompt, `"inputs_file":"`+tc.path+`"`) {
			t.Errorf("%s: prompt of %d bytes without the file's path", name, len(r.prompt))
		}
		var sha string
		if err := f.pool.QueryRow(t.Context(), `SELECT coalesce(source_sha256,'') FROM agent_runs WHERE id=$1`, r.id).Scan(&sha); err != nil || sha == "" {
			t.Fatalf("%s: the run has no files: %v", name, err)
		}
		if got := f.source(t)["mission/files/team-inputs.json"]; got != string(inputs(api.AgentRunInputsMaxBytes)) {
			t.Errorf("%s: the file has %d bytes", name, len(got))
		}
		f.sql(t, `UPDATE agent_runs SET queued_at=queued_at-interval '1 hour'`)
	}
	tooLarge := webhook()
	tooLarge.Inputs = inputs(api.AgentRunInputsMaxBytes + 1)
	if _, err := f.store.TriggerTeam(t.Context(), tooLarge, time.Now()); !errors.Is(err, agentstore.ErrMissionInput) {
		t.Fatalf("too large: %v", err)
	}
	f.start(t, owner, "", api.StartAgentTeamRequest{Inputs: inputs(api.AgentTeamInputsMaxBytes + 1)}, 400)
}
