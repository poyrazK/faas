package templates

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// adr: 20261223120000 — the starter's agents pass the deploy's checks on the
// smallest plan that has agents, also once its README's pull request step is
// done.
func TestPRReviewerStarter(t *testing.T) {
	dir, cleanup, err := MaterializeForTest("pr-reviewer")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	file := filepath.Join(dir, "gregale.yaml")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	reviewer := checkPRReviewer(t, dir)
	if len(reviewer.Triggers) != 0 || len(reviewer.Deliver) != 0 || len(reviewer.Tests) != 2 {
		t.Fatalf("a first deploy needs no repository and runs two cases: %+v", reviewer)
	}

	var on []string
	for _, line := range strings.Split(string(raw), "\n") {
		for _, key := range []string{"deliver: [", "triggers:", "  - github:", "    repository:", "    actions:"} {
			if rest, found := strings.CutPrefix(line, "    # "); found && strings.HasPrefix(rest, key) {
				line = "    " + rest
			}
		}
		on = append(on, line)
	}
	if err := os.WriteFile(file, []byte(strings.Join(on, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	reviewer = checkPRReviewer(t, dir)
	if len(reviewer.Triggers) != 1 || reviewer.Triggers[0].Repository != "your-org/your-repo" || len(reviewer.Deliver) != 1 {
		t.Fatalf("the commented pull request settings do not work: %+v", reviewer)
	}
}

// The diffs of the test cases are ones git accepts, so a reviewer has no reason
// to call the good one broken.
func TestPRReviewerTestDiffsAreValid(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	for _, name := range []string{"bug", "good"} {
		raw, err := FS.ReadFile("pr-reviewer/agents/tests/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var inputs struct {
			Diff string `json:"diff"`
		}
		if err := json.Unmarshal(raw, &inputs); err != nil || inputs.Diff == "" {
			t.Fatalf("%s: diff %q, %v", name, inputs.Diff, err)
		}
		cmd := exec.Command(git, "apply", "--numstat", "-")
		cmd.Dir = t.TempDir() // in a repository, git skips files outside the current folder
		cmd.Stdin = strings.NewReader(inputs.Diff)
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "cart.js") {
			t.Errorf("%s: git apply: %v: %s", name, err, out)
		}
	}
}

// checkPRReviewer resolves the project as a deploy does and returns its
// reviewer.
func checkPRReviewer(t *testing.T, dir string) gregalemanifest.AgentConfig {
	t.Helper()
	m, ok, err := gregalemanifest.Load(dir)
	if err != nil || !ok {
		t.Fatalf("load: %t, %v", ok, err)
	}
	if err := m.ValidateForPlan(api.PlanHobby); err != nil {
		t.Fatal(err)
	}
	if err := m.ResolveAgents(func(file string, _ int) ([]byte, error) {
		return os.ReadFile(filepath.Join(dir, filepath.FromSlash(file)))
	}); err != nil {
		t.Fatal(err)
	}
	if !m.AgentsOnly || len(m.Agents) != 2 || m.Agents[0].Name != "pr-reviewer" {
		t.Fatalf("agents = %+v", m.Agents)
	}
	for i := range m.Agents {
		if m.Agents[i].PromptText == "" {
			t.Errorf("%s has no prompt", m.Agents[i].Name)
		}
		if _, err := m.Agents[i].AgentTests(); err != nil {
			t.Error(err)
		}
	}
	return m.Agents[0]
}
