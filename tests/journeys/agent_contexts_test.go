package journeys

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// agentContextJourney is the state TestAgentContexts' steps share.
type agentContextJourney struct {
	gw    *aiGatewayJourney
	name  string // the package
	calls int    // context runs started, for unique run keys
}

// TestAgentContexts is the agent context package journey
// (ADR-20261218233807): a builder pushes a package of rules and knowledge,
// an app's AI gateway call gets its rules, the inspector shows what the run
// used, a binding gives the app the package without a header, a canary whose
// runs fail rolls itself back, and a promoted version is rolled back by hand.
//
// The run's shared probe is the provider. It reports the markers in the
// messages it received, so the journey sees the text the model saw. No real
// provider key is needed.
func TestAgentContexts(t *testing.T) {
	tg := needs(t, tierFull, true)
	contextsReleased(t, tg)
	t.Parallel()
	j := &agentContextJourney{gw: &aiGatewayJourney{tg: tg}, name: tg.slug("context")}
	// Apps are made here, not in a step: a step's cleanups run when it ends.
	j.gw.caller = tg.app(t, "context-caller")
	t.Cleanup(func() {
		tg.run(t, time.Minute, "agent", "package", "delete", j.name)
		j.gw.cleanup(t)
	})
	s := newStory(t)
	s.step("ai_gateway_enabled", func(t *testing.T) { featureEnabled(t, tg, "ai-gateway") })
	s.step("push_package", j.push)
	s.check("read_and_search", j.readAndSearch)
	s.step("deploy_caller", j.gw.deployCaller)
	s.step("add_ai", j.gw.addAI)
	s.step("price", func(t *testing.T) {
		tg.ok(t, time.Minute, "ai", "prices", "set", j.gw.integration, "--price", "model=gpt-e2e-probe,input=10,output=20")
	})
	s.step("redeploy_caller", j.gw.redeployCaller)
	s.step("call_gets_the_rules", j.callGetsRules)
	s.check("run_inspected", j.inspectRun)
	s.check("rule_joins_its_task", j.ruleJoinsItsTask)
	s.check("outcome_recorded", j.recordOutcome)
	s.check("usage_counts_the_files", j.usage)
	s.check("unknown_package_refused", j.unknownRefused)
	s.check("binding_needs_no_header", j.bind)
	s.check("failing_canary_rolls_back", j.canary)
	s.check("promote_and_rollback", j.promoteAndRollBack)
	s.step("delete_package", j.remove)
}

// contextsReleased skips the test unless agent contexts are on for the account.
func contextsReleased(t *testing.T, tg *target) {
	t.Helper()
	(&agentToolsJourney{tg: tg}).released(t, "agent-contexts")
}

// contextMarker is the text of version's rules (pinned) or knowledge (read
// on demand) that the provider stand-in can recognise.
func (j *agentContextJourney) contextMarker(kind string, version int) string {
	return fmt.Sprintf("e2e-context-%s-%s-v%d", j.gw.tg.runID, kind, version)
}

// source writes the package's files as they are in version.
func (j *agentContextJourney) source(t *testing.T, version int) string {
	t.Helper()
	dir := t.TempDir()
	for path, content := range map[string]string{
		"context.yaml":          "name: " + j.name + "\ndescription: Rules of the journey's shop agent\n",
		"instructions/rules.md": "# Rules\n\nSign every answer with " + j.contextMarker("rules", version) + ".\n",
		"rules/sql.md":          "---\ndescription: SQL style\npaths: ['*.sql']\n---\nEnd every query with " + j.contextMarker("sql", 1) + ".\n",
		"knowledge/refunds.md":  "# Refunds\n\nA refund takes five working days. " + j.contextMarker("knowledge", 1) + "\n",
	} {
		file := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func (j *agentContextJourney) pushVersion(t *testing.T, version int) map[string]any {
	t.Helper()
	return object(t, j.gw.tg.ok(t, time.Minute, "agent", "package", "push", j.source(t, version)).stdout)
}

// push makes version 1, which is live, and version 2, which is a draft.
// Pushing the same files again makes nothing.
func (j *agentContextJourney) push(t *testing.T) {
	first := j.pushVersion(t, 1)
	if str(first, "created") != "true" || str(first, "version.version") != "1" || str(first, "version.live") != "true" {
		t.Fatalf("the first push should make version 1 live: %s", compact(first))
	}
	if again := j.pushVersion(t, 1); str(again, "created") != "false" || str(again, "version.version") != "1" {
		t.Fatalf("pushing the same files should return version 1: %s", compact(again))
	}
	second := j.pushVersion(t, 2)
	if str(second, "created") != "true" || str(second, "version.version") != "2" || str(second, "version.live") != "false" {
		t.Fatalf("the second push should make version 2 a draft: %s", compact(second))
	}
	diff := object(t, j.gw.tg.ok(t, time.Minute, "agent", "package", "diff", j.name, "--from", "1", "--to", "2").stdout)
	if compact(field(diff, "changed")) != `["instructions/rules.md"]` || compact(field(diff, "added")) != "[]" || compact(field(diff, "removed")) != "[]" {
		t.Fatalf("the versions differ in the rules only: %s", compact(diff))
	}
}

func (j *agentContextJourney) readAndSearch(t *testing.T) {
	tg := j.gw.tg
	res := object(t, tg.ok(t, time.Minute, "agent", "package", "resolve", j.name).stdout)
	pinned := map[string]string{}
	for _, f := range asList(field(res, "files")) {
		pinned[str(f, "path")] = str(f, "pinned")
	}
	if str(res, "root.version") != "1" || pinned["instructions/rules.md"] != "true" || pinned["knowledge/refunds.md"] == "true" {
		t.Errorf("live should resolve to version 1 with only the rules pinned: %s", compact(res))
	}
	index := object(t, tg.ok(t, time.Minute, "agent", "package", "render", j.name).stdout)
	if !strings.Contains(str(index, "markdown"), "knowledge/refunds.md") {
		t.Errorf("the index should name the knowledge file: %s", compact(index))
	}
	if body := string(tg.ok(t, time.Minute, "agent", "package", "read", j.name, "knowledge/refunds.md").stdout); !strings.Contains(body, j.contextMarker("knowledge", 1)) {
		t.Errorf("read should print the file: %s", tail(body, 300))
	}
	found := object(t, tg.ok(t, time.Minute, "agent", "package", "search", j.name, "refund").stdout)
	if !slices.ContainsFunc(asList(field(found, "hits")), func(h any) bool { return str(h, "path") == "knowledge/refunds.md" }) {
		t.Errorf("search should find the refunds file: %s", compact(found))
	}
}

func (j *agentContextJourney) runKey(kind string) string {
	j.calls++
	return fmt.Sprintf("%s-%s-%d", j.name, kind, j.calls)
}

// call makes one AI call in run, naming context unless it is empty.
func (j *agentContextJourney) call(context, run string) (map[string]any, string) {
	query := url.Values{"max_tokens": {"100"}, "run": {run}}
	if context != "" {
		query.Set("context", context)
	}
	return j.gw.tryAICallPath("/ai?" + query.Encode())
}

// served reports whether the call was answered with version of the package:
// the header names it and the provider got its rules, once, as a system
// block, and no other file.
func (j *agentContextJourney) served(doc map[string]any, version int) bool {
	return str(doc, "status") == "200" &&
		strings.HasPrefix(str(doc, "context"), fmt.Sprintf("%s@%d;res=", j.name, version)) &&
		compact(field(doc, "body.e2e.context_markers")) == fmt.Sprintf(`["system:%s"]`, j.contextMarker("rules", version))
}

func (j *agentContextJourney) firstRun() string { return j.name + "-first" }

// callGetsRules waits out the caller's wake and rollout. A refused attempt
// records no turn, so the run has one once a call is answered.
func (j *agentContextJourney) callGetsRules(t *testing.T) {
	var doc map[string]any
	eventually(t, "a call naming the package is answered", 2*time.Minute, 5*time.Second, func() (bool, string) {
		var problem string
		doc, problem = j.call(j.name+"@live", j.firstRun())
		return problem == "" && str(doc, "status") == "200", problem + compact(doc)
	})
	if !j.served(doc, 1) {
		t.Fatalf("the provider should get version 1's rules as one system block: %s", compact(doc))
	}
}

func (j *agentContextJourney) showRun(t *testing.T, key string) map[string]any {
	t.Helper()
	return object(t, j.gw.tg.ok(t, time.Minute, "agent", "context", "runs", "show", key).stdout)
}

// inspectRun reads a knowledge file as part of the run, then checks what
// the inspector says about it.
func (j *agentContextJourney) inspectRun(t *testing.T) {
	tg := j.gw.tg
	key := tg.scopedKey(t, "context-read", "apps:read")
	read := fetch(http.MethodGet, tg.api+"/v1/agent-context-packages/"+j.name+"/versions/1/files/knowledge/refunds.md",
		map[string]string{"Authorization": "Bearer " + key, "X-Gregale-Context-Run": j.firstRun()})
	if read.status != http.StatusOK || !strings.Contains(string(read.body), j.contextMarker("knowledge", 1)) {
		t.Fatalf("reading a file in the run: %s", read)
	}
	var run map[string]any
	eventually(t, "the inspector shows the run's call and read", time.Minute, 3*time.Second, func() (bool, string) {
		run = j.showRun(t, j.firstRun())
		return len(asList(field(run, "turn_list"))) > 0 && contextEvent(run, "read", "knowledge/refunds.md") && contextEvent(run, "inject", ""), compact(run)
	})
	turns := intField(t, run, "turns")
	if str(run, "context") != j.name+"@1" || str(run, "source") != "header" ||
		intField(t, run, "input_tokens") != 12*turns || intField(t, run, "output_tokens") != 30*turns || intField(t, run, "cost_millicents") != 72*turns {
		t.Errorf("the run should hold %s@1 and 12 in, 30 out, 72 millicents a call: %s", j.name, compact(run))
	}
	turn := object(t, tg.ok(t, time.Minute, "agent", "context", "runs", "show", j.firstRun(), "--turn", "1").stdout)
	kinds := map[string]bool{}
	for _, segment := range asList(field(turn, "segment_list")) {
		kinds[str(segment, "kind")] = str(segment, "digest") != ""
	}
	if !kinds["injected"] || !kinds["message"] {
		t.Errorf("the turn should be the injected rules and the app's message: %s", compact(turn))
	}
	if strings.Contains(compact(turn), "e2e-context-") {
		t.Errorf("the inspector should not show prompt text: %s", compact(turn))
	}
}

// ruleJoinsItsTask: a call about an SQL file also gets the rule for those, as
// a system block after the rules every call gets. The other calls of the
// journey must not get it, which served checks.
func (j *agentContextJourney) ruleJoinsItsTask(t *testing.T) {
	key := j.runKey("sql")
	query := url.Values{"max_tokens": {"100"}, "run": {key}, "context": {j.name + "@live"}, "case": {"sql"}}
	doc, problem := j.gw.tryAICallPath("/ai?" + query.Encode())
	want := fmt.Sprintf(`["system:%s","system:%s"]`, j.contextMarker("rules", 1), j.contextMarker("sql", 1))
	if problem != "" || str(doc, "status") != "200" || compact(field(doc, "body.e2e.context_markers")) != want {
		t.Fatalf("a call naming db/orders.sql should get the SQL rule: %s %s", problem, compact(doc))
	}
	eventually(t, "the inspector names the rule that was added", time.Minute, 3*time.Second, func() (bool, string) {
		run := j.showRun(t, key)
		return contextEvent(run, "inject", "rules/sql.md"), compact(run)
	})
}

func contextEvent(run map[string]any, kind, path string) bool {
	return slices.ContainsFunc(asList(field(run, "events")), func(e any) bool {
		return str(e, "kind") == kind && (path == "" || str(e, "path") == path)
	})
}

func (j *agentContextJourney) setOutcome(t *testing.T, key, result string) {
	t.Helper()
	j.gw.tg.ok(t, time.Minute, "agent", "context", "outcome", "set", key, result)
}

func (j *agentContextJourney) recordOutcome(t *testing.T) {
	j.setOutcome(t, j.firstRun(), "success")
	if run := j.showRun(t, j.firstRun()); str(run, "outcome.result") != "success" {
		t.Errorf("the run should end in success: %s", compact(run))
	}
}

// usage checks the usage report of version 1: its rules were injected, its
// knowledge file read by the first run, which succeeded.
func (j *agentContextJourney) usage(t *testing.T) {
	report := object(t, j.gw.tg.ok(t, time.Minute, "agent", "package", "usage", j.name, "--version", "1", "--days", "1").stdout)
	files := map[string]any{}
	for _, f := range asList(field(report, "files")) {
		files[str(f, "path")] = f
	}
	rules, refunds := files["instructions/rules.md"], files["knowledge/refunds.md"]
	if rules == nil || refunds == nil {
		t.Fatalf("the report should list both files: %s", compact(report))
	}
	if str(rules, "runs_injected") == "0" || str(rules, "tokens_sent") == "0" || str(refunds, "runs_read") != "1" || str(refunds, "success_rate_used") != "1" {
		t.Errorf("the rules should be injected and the refunds file read by one successful run: %s", compact(report))
	}
}

// unknownRefused: a call that asks for a package Gregale does not have must
// not reach the model without it.
func (j *agentContextJourney) unknownRefused(t *testing.T) {
	doc, problem := j.call(j.name+"-missing@live", j.runKey("missing"))
	if problem != "" || str(doc, "status") != "404" || str(doc, "body.code") != "agent_context_not_found" {
		t.Errorf("a call naming no such package should be refused 404 agent_context_not_found: %s %s", problem, compact(doc))
	}
}

func (j *agentContextJourney) bind(t *testing.T) {
	tg := j.gw.tg
	target := []string{"--app", j.gw.caller, "--integration", j.gw.integration}
	bound := object(t, tg.ok(t, time.Minute, append([]string{"agent", "context", "bind", j.name + "@live"}, target...)...).stdout)
	if str(bound, "context") != j.name+"@live" || num(bound, "pinned_tokens") <= 0 {
		t.Errorf("bind should name the package and its size: %s", compact(bound))
	}
	eventually(t, "a call naming no package gets the bound one", time.Minute, 3*time.Second, func() (bool, string) {
		doc, problem := j.call("", j.runKey("bound"))
		return problem == "" && j.served(doc, 1), problem + compact(doc)
	})
	tg.ok(t, time.Minute, append([]string{"agent", "context", "unbind"}, target...)...)
	eventually(t, "after unbind the call goes out unchanged", time.Minute, 3*time.Second, func() (bool, string) {
		doc, problem := j.call("", j.runKey("unbound"))
		return problem == "" && str(doc, "status") == "200" && compact(field(doc, "body.e2e.context_markers")) == "[]", problem + compact(doc)
	})
}

const (
	// contextCanaryOutcomes is the fewest runs with an outcome per arm a
	// canary may be judged on.
	contextCanaryOutcomes = 5
	// contextCanaryRuns bounds the runs. At 50% each, 60 runs leave an arm
	// with fewer than five about once in 10^11 journeys.
	contextCanaryRuns = 60
)

// canary sends half the runs to version 2 and records every one of them as
// a failure and every live one as a success, so Gregale ends the canary.
func (j *agentContextJourney) canary(t *testing.T) {
	tg := j.gw.tg
	tg.ok(t, time.Minute, "agent", "package", "canary", "set", j.name, "--version", "2", "--percent", "50",
		"--min-runs-with-outcome", strconv.Itoa(contextCanaryOutcomes))
	// The gateway keeps name@live for 15 seconds, so it may not know the
	// canary yet.
	time.Sleep(20 * time.Second)
	arms := map[int]int{}
	for i := 0; i < contextCanaryRuns && (arms[1] < contextCanaryOutcomes || arms[2] < contextCanaryOutcomes); i++ {
		key := j.runKey("canary")
		version := j.canaryRun(t, key)
		if arms[version] == 0 && j.canaryRun(t, key) != version {
			t.Errorf("both calls of run %s should get version %d", key, version)
		}
		arms[version]++
		j.setOutcome(t, key, map[int]string{1: "success", 2: "failure"}[version])
	}
	t.Logf("%d runs on version 1, %d on version 2", arms[1], arms[2])
	var state map[string]any
	eventually(t, "the failing canary rolls back", 2*time.Minute, 5*time.Second, func() (bool, string) {
		state = object(t, tg.ok(t, time.Minute, "agent", "package", "canary", "show", j.name).stdout)
		return str(state, "state") != "active", compact(state)
	})
	if str(state, "state") != "rolled_back" || str(state, "reason") != "success_rate" {
		t.Fatalf("the canary should be rolled back for its success rate: %s", compact(state))
	}
	eventually(t, "runs get only version 1 after the rollback", time.Minute, 5*time.Second, func() (bool, string) {
		// Eight runs in a row all miss a 50% arm once in 256.
		for range 8 {
			doc, problem := j.call(j.name+"@live", j.runKey("after"))
			if problem != "" || !j.served(doc, 1) {
				return false, problem + compact(doc)
			}
		}
		return true, ""
	})
}

// canaryRun makes one call in run key and returns the version it got.
func (j *agentContextJourney) canaryRun(t *testing.T, key string) int {
	t.Helper()
	doc, problem := j.call(j.name+"@live", key)
	for _, version := range []int{1, 2} {
		if problem == "" && j.served(doc, version) {
			return version
		}
	}
	t.Fatalf("a canary run should get version 1 or 2: %s %s", problem, compact(doc))
	return 0
}

func (j *agentContextJourney) promoteAndRollBack(t *testing.T) {
	tg := j.gw.tg
	for _, move := range []struct {
		args           []string
		live, previous int
	}{
		{[]string{"promote", j.name, "2"}, 2, 1},
		{[]string{"rollback", j.name}, 1, 2},
	} {
		doc := object(t, tg.ok(t, time.Minute, append([]string{"agent", "package"}, move.args...)...).stdout)
		if num(doc, "live_version") != float64(move.live) || num(doc, "previous_live_version") != float64(move.previous) {
			t.Errorf("%s should make version %d live, %d before it: %s", move.args[0], move.live, move.previous, compact(doc))
		}
		eventually(t, fmt.Sprintf("calls get version %d after %s", move.live, move.args[0]), time.Minute, 3*time.Second, func() (bool, string) {
			doc, problem := j.call(j.name+"@live", j.runKey(move.args[0]))
			return problem == "" && j.served(doc, move.live), problem + compact(doc)
		})
	}
}

func (j *agentContextJourney) remove(t *testing.T) {
	tg := j.gw.tg
	tg.ok(t, time.Minute, "agent", "package", "delete", j.name)
	if res := tg.run(t, time.Minute, "agent", "package", "get", j.name); res.exit == 0 {
		t.Errorf("the deleted package is still readable: %s", tail(string(res.stdout), 300))
	}
	j.gw.removeIntegration(t)
}

// contextGitJourney is the state TestAgentContextGitSync's steps share. The
// package follows a branch of the run's own, so the journey never writes to
// the fixture's main branch, which TestGitHubDeploys deploys from.
type contextGitJourney struct {
	tg         *target
	name       string // the package
	repo       string
	branch     string
	topic      string // the pull request's branch
	number     int    // the pull request
	lastCommit string
}

const contextGitDir = "e2e-agent-context"

// TestAgentContextGitSync is the journey of a package that follows a branch
// (ADR-20261218233807 amendment 10), on the fixture repository
// (GREGALE_E2E_GITHUB_REPO), which the account's GitHub App installation
// must see. It drives GitHub with the gh CLI: connecting a pushed package
// stores what the branch has as a draft, a push that changes it stores a draft, a push that does not
// stores nothing, and a pull request gets one comment, updated in place.
func TestAgentContextGitSync(t *testing.T) {
	tg := needs(t, tierFull, true)
	repo := os.Getenv("GREGALE_E2E_GITHUB_REPO")
	if repo == "" {
		t.Skip("no fixture repository: set GREGALE_E2E_GITHUB_REPO (scripts/e2e-journeys.sh --github-repo)")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("the gh CLI is not installed")
	}
	contextsReleased(t, tg)
	t.Parallel()
	j := &contextGitJourney{tg: tg, name: tg.slug("context-git"), repo: repo,
		branch: "e2ej-context-" + tg.runID, topic: "e2ej-context-pr-" + tg.runID}
	t.Cleanup(func() {
		tg.run(t, time.Minute, "agent", "package", "delete", j.name)
		if j.number > 0 {
			ghQuiet("pr", "close", strconv.Itoa(j.number), "--repo", repo)
		}
		for _, branch := range []string{j.topic, j.branch} {
			ghQuiet("api", "-X", "DELETE", "repos/"+repo+"/git/refs/heads/"+branch)
		}
	})
	s := newStory(t)
	s.step("make_branch", j.makeBranch)
	s.step("connect_stores_a_draft", j.connect)
	s.step("push_stores_a_draft", j.push)
	s.check("unrelated_push_stores_nothing", j.unrelatedPush)
	s.step("pull_request_comment", j.pullRequest)
	s.check("comment_updated_in_place", j.updatePullRequest)
	s.step("disconnect_keeps_versions", j.disconnect)
}

func (j *contextGitJourney) makeBranch(t *testing.T) {
	head := strings.TrimSpace(gh(t, "api", "repos/"+j.repo+"/git/ref/heads/main", "--jq", ".object.sha"))
	gh(t, "api", "repos/"+j.repo+"/git/refs", "-f", "ref=refs/heads/"+j.branch, "-f", "sha="+head)
	j.createFile(t, contextGitDir+"/context.yaml", "name: "+j.name+"\ndescription: Follows a branch\n")
	j.lastCommit = j.createFile(t, contextGitDir+"/instructions/rules.md", "# Rules\n\nVersion one.\n")
}

// createFile commits a new file to the followed branch and returns the
// commit SHA; ghPutFile changes one that exists.
func (j *contextGitJourney) createFile(t *testing.T, path, content string) string {
	t.Helper()
	return strings.TrimSpace(gh(t, "api", "-X", "PUT", "repos/"+j.repo+"/contents/"+path,
		"-f", "message=e2e journeys context "+j.tg.runID, "-f", "branch="+j.branch,
		"-f", "content="+base64.StdEncoding.EncodeToString([]byte(content)), "--jq", ".commit.sha"))
}

// connect pushes the package first, as the guide does. Cleanup and the sweep
// find a source through its package, so a failed first sync leaves nothing.
func (j *contextGitJourney) connect(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "context.yaml"), []byte("name: "+j.name+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rules.md"), []byte("# Rules\n\nPushed by hand.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	j.tg.ok(t, time.Minute, "agent", "package", "push", dir)
	src := object(t, j.tg.ok(t, 4*time.Minute, "agent", "package", "git", "connect", j.name,
		"--repo", j.repo, "--branch", j.branch, "--path", contextGitDir).stdout)
	if str(src, "state") != "done" || str(src, "synced_commit") != j.lastCommit || str(src, "synced_version") != "2" {
		t.Fatalf("connect should store commit %s as version 2: %s", j.lastCommit, compact(src))
	}
	version := j.version(t, "2")
	if str(version, "live") != "false" || !strings.Contains(str(version, "note"), j.lastCommit[:7]) {
		t.Errorf("version 2 should be a draft and its note should name the commit: %s", compact(version))
	}
}

func (j *contextGitJourney) version(t *testing.T, version string) map[string]any {
	t.Helper()
	return object(t, j.tg.ok(t, time.Minute, "agent", "package", "get", j.name, "--version", version).stdout)
}

// synced waits until the package has read commit by itself.
func (j *contextGitJourney) synced(t *testing.T, commit string) map[string]any {
	t.Helper()
	var src map[string]any
	eventually(t, "GitHub's push syncs commit "+commit, 5*time.Minute, 5*time.Second, func() (bool, string) {
		res := j.tg.run(t, time.Minute, "agent", "package", "git", "status", j.name)
		if len(res.stdout) == 0 {
			return false, res.problem()
		}
		src = object(t, res.stdout)
		return str(src, "state") == "done" && str(src, "synced_commit") == commit, compact(src)
	})
	return src
}

func (j *contextGitJourney) push(t *testing.T) {
	commit := ghPutFile(t, j.repo, j.branch, contextGitDir+"/instructions/rules.md", "# Rules\n\nVersion two.\n", "e2e journeys context "+j.tg.runID)
	if src := j.synced(t, commit); str(src, "synced_version") != "3" {
		t.Fatalf("the push should store version 3: %s", compact(src))
	}
	if live := j.version(t, "live"); str(live, "version") != "1" {
		t.Errorf("a push without --live should leave version 1 live: %s", compact(live))
	}
}

func (j *contextGitJourney) unrelatedPush(t *testing.T) {
	commit := j.createFile(t, "e2e-context-unrelated.txt", "not part of the package\n")
	if src := j.synced(t, commit); str(src, "synced_version") != "3" {
		t.Errorf("a push outside the package should store nothing: %s", compact(src))
	}
}

func (j *contextGitJourney) pullRequest(t *testing.T) {
	head := strings.TrimSpace(gh(t, "api", "repos/"+j.repo+"/git/ref/heads/"+j.branch, "--jq", ".object.sha"))
	gh(t, "api", "repos/"+j.repo+"/git/refs", "-f", "ref=refs/heads/"+j.topic, "-f", "sha="+head)
	ghPutFile(t, j.repo, j.topic, contextGitDir+"/instructions/rules.md", "# Rules\n\nVersion three.\n", "e2e journeys context "+j.tg.runID)
	link := strings.TrimSpace(gh(t, "pr", "create", "--repo", j.repo, "--head", j.topic, "--base", j.branch,
		"--title", "e2e journeys agent context "+j.tg.runID, "--body", "Opened and closed by the Gregale journey suite."))
	number, err := strconv.Atoi(link[strings.LastIndex(link, "/")+1:])
	if err != nil {
		t.Fatalf("gh pr create printed %q", link)
	}
	j.number = number
	j.commentSays(t, "the pull request gets the package's comment", "instructions/rules.md")
}

// commentSays waits for exactly one comment about the package that has text.
func (j *contextGitJourney) commentSays(t *testing.T, what, text string) {
	t.Helper()
	eventually(t, what, 5*time.Minute, 10*time.Second, func() (bool, string) {
		count := strings.TrimSpace(gh(t, "api", fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100", j.repo, j.number),
			"--jq", fmt.Sprintf(`[.[] | select(.body | contains("Agent context") and contains("%s"))] | "\(length) \(map(select(.body | contains("%s"))) | length)"`, j.name, text)))
		return count == "1 1", "comments, comments naming " + text + ": " + count
	})
}

func (j *contextGitJourney) updatePullRequest(t *testing.T) {
	ghPutFile(t, j.repo, j.topic, contextGitDir+"/context.yaml", "name: "+j.name+"\ndescription: Changed in a pull request\n", "e2e journeys context "+j.tg.runID)
	j.commentSays(t, "the same comment names the second change", "context.yaml")
	if latest := j.version(t, "3"); str(latest, "live") != "false" {
		t.Errorf("a pull request should not change the package: %s", compact(latest))
	}
	if res := j.tg.run(t, time.Minute, "agent", "package", "get", j.name, "--version", "4"); res.exit == 0 {
		t.Errorf("a pull request should store no version: %s", tail(string(res.stdout), 300))
	}
}

func (j *contextGitJourney) disconnect(t *testing.T) {
	j.tg.ok(t, time.Minute, "agent", "package", "git", "disconnect", j.name)
	if res := j.tg.run(t, time.Minute, "agent", "package", "git", "status", j.name); res.exit == 0 {
		t.Errorf("the package still follows a branch: %s", tail(string(res.stdout), 300))
	}
	if version := j.version(t, "live"); str(version, "version") != "1" {
		t.Errorf("disconnecting should keep the versions: %s", compact(version))
	}
}
