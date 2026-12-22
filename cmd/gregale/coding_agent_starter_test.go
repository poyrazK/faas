package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
)

func TestCodingAgentStarter(t *testing.T) {
	const name = "coding-agent"
	if slices.Contains(templates.ListedNames(), name) || templates.CategoryFor(name) != "ai" {
		t.Fatal("coding-agent should be an unlisted AI starter")
	}
	dir := filepath.Join(t.TempDir(), "reviewer")
	var stdout, stderr bytes.Buffer
	if code := runCmdInit(name, dir, false, "", &stdout, &stderr); code != 0 {
		t.Fatalf("initialize: %d: %s", code, stderr.String())
	}
	for _, file := range []string{"gregale.yaml", "package.json", "package-lock.json", "README.md", "handler.js", "github.js", "sandbox-job.js", "test/demo.js", "test/fixture.js", "test/review.test.js", ".gitignore", ".gregaleignore"} {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			t.Error(err)
		}
	}
	if !strings.Contains(stdout.String(), "npm ci") || !strings.Contains(stdout.String(), "npm run demo") {
		t.Errorf("missing setup guidance: %s", stdout.String())
	}

	// The generated project must plan a workflow function, never an ordinary
	// request handler that accepts user-supplied workflow journals.
	m, _, err := functionSetManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m == nil {
		t.Fatal("expected a functions project")
	}
	holder := &functionSetWorkflows{}
	d := functionSetDeploy{cwd: dir, projectDir: dir, projectSlug: "reviewer", manifest: m, workflows: holder}
	planned, err := d.plan()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.recordWorkflows(planned); err != nil {
		t.Fatal(err)
	}
	ctx := withFunctionSetWorkflows(withFunctionSetMember(context.Background()), holder)
	got := memberWorkflows(ctx, "reviewer-review", nil)
	if len(got) != 1 || got[0].Name != "review" || got[0].Code == nil || got[0].Code.Path != "/" || got[0].Code.Timeout != 45*time.Second {
		t.Fatalf("review workflows = %+v", got)
	}
}

func TestCodingAgentRequiresProjectDeployment(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "reviewer")
	var stdout, stderr bytes.Buffer
	if code := runCmdInit("coding-agent", dir, true, "", &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "functions project") {
		t.Fatalf("unexpected init --deploy result: %d: %s", code, stderr.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("refused deployment must leave the destination untouched")
	}
	if code := cmdDeployTarball([]string{"--template", "coding-agent", "--name", "reviewer"}); code != 1 {
		t.Fatalf("direct template deployment returned %d", code)
	}
}
