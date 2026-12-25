// adr: 20261224190100
package main

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
)

func TestAgentResultProblem(t *testing.T) {
	schema, err := executionworkflow.CompileResultSchema([]byte(`{"type":"object","required":["verdict"],"properties":{"verdict":{"type":"string"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	req := agentRequest()
	for name, tc := range map[string]struct{ body, want string }{
		"valid":      {`{"verdict":"ok"}`, ""},
		"missing":    {"", "is missing"},
		"no field":   {`{}`, "verdict"},
		"wrong type": {`{"verdict":7}`, "verdict"},
		"not JSON":   {`nope`, "not a JSON object"},
		"array":      {`[1]`, "not a JSON object"},
		"too large":  {`{"verdict":"` + strings.Repeat("x", 64) + `"}`, "at most 64 bytes"},
	} {
		dir := t.TempDir()
		if tc.body != "" {
			if err := os.WriteFile(filepath.Join(dir, agentResultName), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := agentResultProblem(dir, req, schema)
		if err != nil || (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q %v, want %q", name, got, err, tc.want)
		}
	}
	if got, err := agentResultProblem(filepath.Join(t.TempDir(), "none"), req, schema); err != nil || !strings.Contains(got, "missing") {
		t.Errorf("no output directory: %q %v", got, err)
	}
	// A link out of the directory is not a result.
	dir := t.TempDir()
	if err := os.Symlink("/etc/hosts", filepath.Join(dir, agentResultName)); err != nil {
		t.Fatal(err)
	}
	if got, err := agentResultProblem(dir, req, schema); err != nil || !strings.Contains(got, "missing") {
		t.Errorf("a link: %q %v", got, err)
	}
}

func TestAgentRepairSeconds(t *testing.T) {
	req := agentRequest()
	req.TimeoutSec = 100
	for elapsed, want := range map[time.Duration]int{0: 100, 30 * time.Second: 70, 80 * time.Second: api.AgentResultRepairMinSec, 81 * time.Second: 0, time.Hour: 0} {
		if got := agentRepairSeconds(req, elapsed); got != want {
			t.Errorf("after %s: %d, want %d", elapsed, got, want)
		}
	}
	// The request's timeout can hold approval waits that never came.
	req.TimeoutSec, req.Repair = 700, &agentrunproto.Repair{TimeoutSec: 100}
	if got := agentRepairSeconds(req, 95*time.Second); got != 0 {
		t.Errorf("5 seconds before the host's deadline: %d", got)
	}
	if got := agentRepairSeconds(req, 30*time.Second); got != 70 {
		t.Errorf("with 70 seconds left: %d", got)
	}
	if got := boundedFailure(strings.Repeat("é", agentrunproto.MaxFailureMessageBytes)); len(got) > agentrunproto.MaxFailureMessageBytes || !utf8.ValidString(got) {
		t.Errorf("a failure of %d bytes", len(got))
	}
}

func TestAgentBaselineStaysWithTheWorkspace(t *testing.T) {
	work := t.TempDir()
	if _, err := loadAgentBaseline(work); err == nil {
		t.Fatal("read a baseline that was never kept")
	}
	base := agentrunproto.CheckoutBaseline{"a.txt": "100644:ab"}
	if err := saveAgentBaseline(work, base); err != nil {
		t.Fatal(err)
	}
	if got, err := loadAgentBaseline(work); err != nil || !maps.Equal(got, base) {
		t.Fatalf("baseline %v %v", got, err)
	}
}

func TestAddRepositoryChanges(t *testing.T) {
	repo, content := t.TempDir(), strings.Repeat("n", 150)
	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	req := agentRequest()
	req.MaxOutputBytes, req.Changes = 400, &agentrunproto.Changes{MaxFiles: 5, MaxBytes: 200}
	add := func(files ...agentrunproto.OutputFile) (agentrunproto.RepositoryChanges, int, error) {
		t.Helper()
		out := agentOutputs{files: files}
		if err := addRepositoryChanges(context.Background(), &out, repo, agentrunproto.CheckoutBaseline{}, req); err != nil {
			return agentrunproto.RepositoryChanges{}, 0, err
		}
		last := out.files[len(out.files)-1]
		var got agentrunproto.RepositoryChanges
		if err := json.Unmarshal(last.Content, &got); err != nil || last.Name != api.AgentRepositoryChangesFile {
			t.Fatalf("%s: %s %v", last.Name, last.Content, err)
		}
		return got, len(out.files), nil
	}
	// The run's own file of that name gives way.
	got, n, err := add(agentrunproto.NewOutputFile(api.AgentRepositoryChangesFile, []byte("mine")), agentrunproto.NewOutputFile("a", []byte("a")))
	if err != nil || n != 2 || len(got.Files) != 1 || got.Files[0].Path != "new.txt" || string(got.Files[0].Content) != content {
		t.Fatalf("changes %+v in %d files, %v", got, n, err)
	}
	if got, _, err := add(agentrunproto.NewOutputFile("a", make([]byte, 300))); err != nil || len(got.Files) != 0 || !strings.Contains(got.Error, "do not fit") {
		t.Fatalf("without room for the changes: %+v %v", got, err)
	}
	if _, _, err := add(agentrunproto.NewOutputFile("a", nil), agentrunproto.NewOutputFile("b", nil)); err == nil {
		t.Fatal("added a file past the limit")
	}
}
