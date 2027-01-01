package journeys

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	handoffConversation = "5d0f3f0e-8f0b-4c53-9b55-6c1c6f7f2a01"
	// handoffRepo is a small public repository the sandbox can fetch from.
	handoffRepo = "https://github.com/octocat/Hello-World.git"
)

var (
	handoffSession    = regexp.MustCompile(`Sandbox ([0-9a-f-]{36})\.`)
	handoffProjectKey = regexp.MustCompile(`[^a-zA-Z0-9]`)
)

// handoff drives `gregale sandbox handoff` and `handoff pull`
// (ADR-20261227143703) without a model: the journey plays Claude Code's part
// on both sides, so no sign-in is needed.
//   - the repository, an unpushed commit, an uncommitted file and the
//     conversation reach a sandbox of their own;
//   - a commit, a file and a turn made there come back: the commit on
//     gregale/<session>, with the branch here where it was;
//   - a second pull changes nothing.
//
// Skips where the CLI predates the handoff or git cannot clone.
func (j *sandboxJourney) handoff(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	local, config := filepath.Join(root, "repo"), filepath.Join(root, "claude")
	git := func(args ...string) string {
		t.Helper()
		out, err := handoffGit(local, args...)
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, tail(out, 500))
		}
		return out
	}
	if out, err := handoffGit(root, "clone", "-q", handoffRepo, local); err != nil {
		t.Skipf("git cannot clone %s here: %v: %s", handoffRepo, err, tail(out, 300))
	}
	writeJourneyFiles(t, local, map[string]string{"local.txt": "committed here"})
	git("add", "local.txt")
	git("commit", "-qm", "a local commit")
	head := git("rev-parse", "HEAD")
	writeJourneyFiles(t, local, map[string]string{"draft.txt": "not committed"})
	conversation := filepath.Join(config, "projects", handoffProjectKey.ReplaceAllString(local, "-"), handoffConversation+".jsonl")
	sent := handoffTurn("fix the login")
	writeJourneyFiles(t, filepath.Dir(conversation), map[string]string{filepath.Base(conversation): sent})

	// The CLI hides the command until it is announced (capability
	// sandbox-handoff).
	env := []string{"CLAUDE_CONFIG_DIR=" + config, "CLAUDE_CODE_SESSION_ID=", "FAAS_CAPABILITY_FLAGS_RELEASE_ALL=1"}
	res := j.tg.runWithEnv(t, env, 5*time.Minute, "sandbox", "handoff", local, "--to", "/workspace/app", "--send-conversation", "--no-open", "--json")
	if m := handoffSession.FindSubmatch(res.stderr); m != nil {
		id := string(m[1])
		t.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key) })
	}
	if said := string(res.stderr) + string(res.stdout); res.exit != 0 && (strings.Contains(said, "nknown command") || strings.Contains(said, "nknown subcommand")) {
		t.Skip("this gregale CLI has no sandbox handoff")
	}
	id := str(j.report(t, "handoff", res, 0), "sandbox_id")
	token := j.waitReady(t, id)
	there := "$HOME/.claude/projects/-workspace-app/" + handoffConversation + ".jsonl"
	if got := j.mustRunIn(t, id, token, "cd /workspace/app && git rev-parse HEAD && cat draft.txt && echo && cat "+there); got != head+"\nnot committed\n"+strings.TrimSpace(sent) {
		t.Fatalf("the sandbox holds %q, want HEAD %s, the draft and the conversation", tail(got, 800), head)
	}

	turn := handoffTurn("and the logout")
	tip := j.mustRunIn(t, id, token, "cd /workspace/app && echo made-there > there.txt && git add there.txt && "+
		"git -c user.name=e2e -c user.email=e2e@example.com commit -qm there && printf '%s\\n' '"+strings.TrimSpace(turn)+"' >> "+there+" && git rev-parse HEAD")
	branch := "gregale/" + id
	for _, pull := range []struct{ name, conversation string }{{"pull", "replaced"}, {"second pull", "unchanged"}} {
		report := j.report(t, pull.name, j.tg.runWithEnv(t, env, 5*time.Minute, "sandbox", "handoff", "pull", id, "--json"), 0)
		if str(report, "commits.status") != "returned" || str(report, "commits.branch") != branch || num(report, "commits.count") != 1 ||
			str(report, "conversation.status") != pull.conversation {
			t.Fatalf("%s: report = %s", pull.name, compact(report))
		}
		if got := git("rev-parse", branch, "HEAD"); got != tip+"\n"+head {
			t.Fatalf("%s: %s and HEAD are %q, want %s and %s", pull.name, branch, got, tip, head)
		}
		if got, _ := os.ReadFile(filepath.Join(local, "there.txt")); string(got) != "made-there\n" {
			t.Errorf("%s: there.txt = %q", pull.name, got)
		}
		if got, _ := os.ReadFile(conversation); string(got) != sent+turn {
			t.Errorf("%s: the conversation holds %q", pull.name, tail(string(got), 800))
		}
	}
}

// handoffTurn is one prompt as Claude Code records it. It holds no single
// quote, so a shell can write it.
func handoffTurn(prompt string) string {
	return fmt.Sprintf(`{"type":"user","origin":{"kind":"human"},"message":{"role":"user","content":%q},"sessionId":%q}`+"\n", prompt, handoffConversation)
}

// handoffGit runs git without the machine's configuration or a prompt.
func handoffGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=e2e", "GIT_AUTHOR_EMAIL=e2e@example.com", "GIT_COMMITTER_NAME=e2e", "GIT_COMMITTER_EMAIL=e2e@example.com")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}
