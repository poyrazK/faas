package agents_test

// ADR-20261229103500 §7, against migrated Postgres: a team's result is
// delivered once, when its mission finishes.
import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	teamBucket       = "b1000000-0000-4000-8000-000000000001"
	pullRequestTeams = "    triggers: [{github: pull_request, repository: acme/app, actions: [opened]}]\n"
)

// delivering is the fixture's team with the given deliveries.
func delivering(extra string, deliver ...string) string {
	return strings.Replace(teamYAML, "    budget_usd: 5\n", "    budget_usd: 5\n"+extra+"    deliver: ["+strings.Join(deliver, ", ")+"]\n", 1)
}

func newDeliveringFixture(t *testing.T) *teamFixture {
	t.Helper()
	f := newTeamFixture(t)
	f.withFiles(t)
	f.h.RunWorkspacesEnabled = func(state.Account) bool { return true }
	f.sql(t, `INSERT INTO github_installations (account_id, installation_id, default_branch, sealed_install_token, token_expires_at, audit_github_login)
	 VALUES ($1, 7, 'main', '\x01', now() + interval '1 hour', 'acme')`, callbackAccount)
	f.sql(t, `UPDATE apps SET org_id=$2 WHERE id=$1`, eventApp, missionOrg)
	f.sql(t, `INSERT INTO object_buckets (id, account_id, app_id, org_id, name, scope, region, backend_id, backend_fingerprint, physical_name, state)
	 SELECT $1,account_id,id,org_id,'reports','default','bhs','b1',repeat('a',64),'p-reports','ready' FROM apps WHERE id=$2`, teamBucket, eventApp)
	return f
}

// queued lists the deliveries of every run, as "type state repository#number".
func (f *teamFixture) queued(t *testing.T, run string) string {
	t.Helper()
	var out string
	if err := f.pool.QueryRow(t.Context(), `SELECT coalesce(string_agg(destination||' '||state||' '||coalesce(repository,'-')||'#'||coalesce(number,0), ', ' ORDER BY ordinal), '')
	 FROM agent_deliveries WHERE run_id=$1`, run).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// shown lists the deliveries the mission reports.
func (f *teamFixture) shown(t *testing.T) string {
	t.Helper()
	var out []string
	for _, d := range f.current(t).Team.Deliveries {
		s := d.Type + " " + d.State
		if d.Outcome != nil {
			s += " " + d.Outcome.Code
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func TestTeamDeliversForItsPullRequest(t *testing.T) {
	f := newDeliveringFixture(t)
	f.deploy(t, delivering(pullRequestTeams, "{type: github_comment, field: text}", "{type: github_check}", "{type: github_pull_request}", "{type: bucket, bucket: reports, prefix: notes/}"))
	comment := func(number int64, after time.Duration, replaced ...string) (mission, key string) {
		t.Helper()
		f.mission = f.starts(t, f.pullRequest(number, "replace", after), replaced...)
		f.end(t, f.next(t, "lead")[0], `{"tasks":[]}`)
		write := f.next(t, "writer")[0]
		for _, want := range []string{"opened as a pull request", `"text", a comment on the pull request`} {
			if !strings.Contains(write.prompt, want) {
				t.Fatalf("no %q in the prompt: %s", want, write.prompt)
			}
		}
		f.outputs(t, write.id, `{"text":"draft","check":{"conclusion":"success","title":"Notes"}}`,
			map[string]string{api.AgentRepositoryChangesFile: `{"files":[]}`, "notes.md": "x"})
		check := f.next(t, "reviewer")[0]
		if !strings.Contains(check.prompt, "what an earlier run of the result task changed") || strings.Contains(check.prompt, "a comment on the pull request") {
			t.Fatalf("check's prompt: %s", check.prompt)
		}
		if got := f.queued(t, write.id); got != "" || f.shown(t) != "" {
			t.Fatalf("delivered before the check: %q %q", got, f.shown(t))
		}
		f.end(t, check, `{"approved":true}`)
		f.next(t)
		if s := f.current(t).State; s != "finished" {
			t.Fatalf("mission is %s, tasks %s", s, f.states(t))
		}
		want := fmt.Sprintf("github_comment pending acme/app#%d, github_check pending acme/app#%d, github_pull_request pending acme/app#", number, number)
		if got := f.queued(t, write.id); !strings.HasPrefix(got, want) || !strings.HasSuffix(got, "bucket pending -#0") {
			t.Fatalf("queued %q", got)
		}
		if got := f.shown(t); got != "github_comment pending, github_check pending, github_pull_request pending, bucket pending" {
			t.Fatalf("shown %q", got)
		}
		var body, bucket string
		if err := f.pool.QueryRow(t.Context(), `SELECT c.idempotency_key, c.body, b.bucket_id::text||' '||b.bucket_app_id::text||' '||b.object_prefix
		 FROM agent_deliveries c JOIN agent_deliveries b ON b.run_id=c.run_id AND b.destination='bucket'
		 WHERE c.run_id=$1 AND c.destination='github_comment'`, write.id).Scan(&key, &body, &bucket); err != nil {
			t.Fatal(err)
		}
		if body != "draft" || bucket != teamBucket+" "+eventApp+" notes/" {
			t.Fatalf("body %q bucket %q", body, bucket)
		}
		return f.mission, key
	}
	_, first := comment(7, 0)
	// A later mission of the pull request updates the same comment.
	if _, again := comment(7, time.Minute); again != first {
		t.Fatal("the team wrote a second comment")
	}
	if _, other := comment(8, 0); other == first {
		t.Fatal("two pull requests share a comment")
	}
	claims, _, err := f.store.ClaimDeliveries(t.Context(), "token", time.Minute, 10)
	if err != nil || len(claims) == 0 {
		t.Fatalf("claims %+v %v", claims, err)
	}
	for _, c := range claims {
		if c.Team != "notes" || c.AgentName != "writer" {
			t.Errorf("claim of team %q, agent %q", c.Team, c.AgentName)
		}
	}
}

// Only the run of the result task prepares what the team delivers.
func TestTeamResultRunClaimsItsDeliveries(t *testing.T) {
	f := newDeliveringFixture(t)
	f.deploy(t, delivering(pullRequestTeams, "{type: github_pull_request}", "{type: email, field: text}"))
	claim := func(agent, want string) {
		t.Helper()
		c, found, err := f.store.ClaimRun(t.Context(), "agentd", "token", time.Minute, func(string) int { return 5 })
		var got []string
		for _, d := range c.Deliveries {
			got = append(got, d.Type)
		}
		if err != nil || !found || c.AgentName != agent || strings.Join(got, " ") != want {
			t.Fatalf("claimed %s with %v, %v %v; want %s with %q", c.AgentName, got, found, err, agent, want)
		}
	}
	run := func(want string) {
		t.Helper()
		lead := f.next(t, "lead")[0]
		claim("lead", "")
		f.end(t, lead, `{"tasks":[]}`)
		write := f.next(t, "writer")[0]
		claim("writer", want)
		f.end(t, write, `{"text":"draft"}`)
		f.end(t, f.next(t, "reviewer")[0], `{"approved":true}`)
		f.next(t)
	}
	f.mission = f.starts(t, f.pullRequest(7, "replace", 0))
	run("github_pull_request email")
	// Started by hand, there is no pull request and no repository to change.
	f.begin(t, owner)
	run("email")
	if got := f.shown(t); got != "github_pull_request skipped no_pull_request, email pending" {
		t.Fatalf("shown %q", got)
	}
}

// A delivery with nothing to send fails; it does not hold the mission open.
func TestTeamDeliveryWithoutItsField(t *testing.T) {
	f := newDeliveringFixture(t)
	f.deploy(t, delivering("", "{type: email, field: letter}"))
	f.begin(t, owner)
	f.end(t, f.toCheck(t), `{"approved":true}`)
	f.next(t)
	if got := f.shown(t); got != "email failed result_field_missing" || f.current(t).State != "finished" {
		t.Fatalf("shown %q, mission %s", got, f.current(t).State)
	}
}

func TestTeamDeliverySkipped(t *testing.T) {
	f := newDeliveringFixture(t)
	f.deploy(t, delivering("", "{type: email, field: text}"))

	// A person finished the mission before the team was done.
	f.begin(t, owner)
	f.toCheck(t)
	f.do(t, owner, "POST", "./finish", nil, 200, nil)
	if got := f.shown(t); got != "email skipped finished_early" {
		t.Fatalf("shown %q", got)
	}
	var n int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_deliveries`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d deliveries, %v", n, err)
	}
	// Somebody else than a hosted agent did the result task.
	f.sql(t, `UPDATE agent_runs SET state='cancelled', finished_at=now() WHERE finished_at IS NULL`)
	f.begin(t, owner)
	check := f.toCheck(t)
	f.sql(t, `UPDATE agent_mission_task_claims SET run_id=NULL, run_budget_millicents=NULL, run_open=false WHERE mission_id=$1 AND number=2`, f.mission)
	f.end(t, check, `{"approved":true}`)
	f.next(t)
	if got := f.shown(t); got != "email skipped no_agent_run" || f.current(t).State != "finished" {
		t.Fatalf("shown %q", got)
	}
	// A cancelled mission reports none.
	f.sql(t, `UPDATE agent_runs SET state='cancelled', finished_at=now() WHERE finished_at IS NULL`)
	f.begin(t, owner)
	f.do(t, owner, "POST", "./cancel", nil, 200, nil)
	if got := f.shown(t); got != "" {
		t.Fatalf("shown %q", got)
	}
}

func TestTeamDeployOfAnUnknownBucket(t *testing.T) {
	f := newDeliveringFixture(t)
	f.sql(t, `UPDATE object_buckets SET name='other'`)
	yaml := delivering("", "{type: bucket, bucket: reports}")
	acct := state.Account{ID: callbackAccount, Plan: api.PlanPro}
	if _, prob := f.h.ResolveTeams(t.Context(), acct, eventApp, teamBuckets, manifestWithPrompt(t, yaml)); prob == nil || prob.Status != 422 ||
		!strings.Contains(prob.Detail, "teams.notes") || !strings.Contains(prob.Detail, "reports") {
		t.Fatalf("deployed without its bucket: %+v", prob)
	}
	// The scope's own bucket is the one that counts.
	f.sql(t, `UPDATE object_buckets SET name='reports'`)
	staging := agentstore.DeployTarget{AppID: eventApp, Scope: "staging"}
	if _, prob := f.h.ResolveTeams(t.Context(), acct, eventApp, staging, manifestWithPrompt(t, yaml)); prob == nil || prob.Status != 422 {
		t.Fatalf("used another scope's bucket: %+v", prob)
	}
}

// Redacting the result while it is checked keeps it from being sent.
func TestTeamDoesNotDeliverARedactedResult(t *testing.T) {
	f := newDeliveringFixture(t)
	f.deploy(t, delivering("", "{type: email, field: text}", "{type: bucket, bucket: reports}"))
	f.begin(t, owner)
	redact := func() {
		t.Helper()
		var page api.AgentMissionTaskMessageList
		f.do(t, owner, "GET", "./tasks/2/messages", nil, 200, &page)
		for _, m := range page.Messages {
			if m.Kind == agentstore.TaskResult && !m.Redacted {
				f.do(t, owner, "DELETE", fmt.Sprintf("./tasks/2/messages/%d", m.Seq), nil, 200, nil)
				return
			}
		}
		t.Fatal("no result to redact")
	}
	check := f.toCheck(t)
	redact()
	f.end(t, check, `{"approved":true}`)
	f.next(t)
	if got := f.shown(t); got != "email skipped result_redacted, bucket skipped result_redacted" || f.current(t).State != "finished" {
		t.Fatalf("shown %q", got)
	}
	var n int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_deliveries`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d deliveries, %v", n, err)
	}

	// Work done again after the redaction has a new result to send.
	f.begin(t, owner)
	check = f.toCheck(t)
	redact()
	f.end(t, check, `{"approved":false}`)
	f.end(t, f.next(t, "writer")[0], `{"text":"clean"}`)
	f.end(t, f.next(t, "reviewer")[0], `{"approved":true}`)
	f.next(t)
	if got := f.shown(t); got != "email pending, bucket delivered no_output_files" {
		t.Fatalf("shown %q", got)
	}
}

// A run that goes on in a kept workspace lists only what it changed, so the
// bucket also gets the other files of the run it went on from.
func TestTeamBucketGetsTheFilesOfContinuedRuns(t *testing.T) {
	f := newDeliveringFixture(t)
	f.deploy(t, delivering("", "{type: bucket, bucket: reports}"))
	for name, tc := range map[string]struct {
		continued bool
		second    map[string]string
		want      string
	}{
		"went on and changed one": {true, map[string]string{"a.md": "two"}, "a.md:3:new b.md:3:old"},
		"went on, changed none":   {true, nil, "a.md:3:old b.md:3:old"},
		"started over":            {false, map[string]string{"a.md": "two"}, "a.md:3:new"},
	} {
		t.Run(name, func(t *testing.T) {
			f.begin(t, owner)
			f.end(t, f.next(t, "lead")[0], `{"tasks":[]}`)
			first := f.next(t, "writer")[0]
			f.outputs(t, first.id, `{"text":"1"}`, map[string]string{"a.md": "one", "b.md": "one", api.AgentRepositoryChangesFile: "{}"})
			f.end(t, f.next(t, "reviewer")[0], `{"approved":false}`)
			second := f.next(t, "writer")[0]
			f.sql(t, `DELETE FROM agent_run_continuations WHERE run_id=$1`, second.id)
			if tc.continued {
				f.sql(t, `INSERT INTO agent_run_continuations (run_id, account_id, from_run_id) VALUES ($1,$2,$3)`, second.id, callbackAccount, first.id)
			}
			f.outputs(t, second.id, `{"text":"2"}`, tc.second)
			f.end(t, f.next(t, "reviewer")[0], `{"approved":true}`)
			f.next(t)
			claims, _, err := f.store.ClaimDeliveries(t.Context(), "token", time.Minute, 10)
			if err != nil || len(claims) != 1 || claims[0].RunID != second.id {
				t.Fatalf("claims %+v %v, shown %s", claims, err, f.shown(t))
			}
			var got []string
			for _, file := range claims[0].Files {
				from := "new"
				if strings.Contains(file.Key, first.id) {
					from = "old"
				}
				got = append(got, fmt.Sprintf("%s:%d:%s", file.Name, file.Size, from))
			}
			slices.Sort(got)
			if strings.Join(got, " ") != tc.want {
				t.Fatalf("bucket gets %v, want %s", got, tc.want)
			}
		})
	}
}
