package agents_test

// The RAP manifest is rendered from the tool catalog (pkg/agenttools,
// ADR-20261027090016 amendment 4). These tests pin what it serves, byte for
// byte: an edit to a tool's declaration shows up here as a diff a reviewer
// reads. Rewrite the files with UPDATE_RAP_TOOLSET_GOLDEN=1.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const toolsetGoldenDir = "testdata/rap-toolset"

// toolsetSwitches are the handler switches that change the manifest, in the
// order a variant's name lists them.
var toolsetSwitches = []struct {
	name string
	set  func(*agents.Handler)
}{
	{"extract", func(h *agents.Handler) { h.BrowserExtract = true }},
	{"form", func(h *agents.Handler) { h.BrowserFormActions = true }},
	{"browser_type_secret", func(h *agents.Handler) { h.BrowserTypeSecret = true }},
	{"desktop", func(h *agents.Handler) {
		h.DesktopOpen = func(context.Context, state.Account, string, []api.SandboxCredential, agentstore.SandboxActionArgs,
			agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, *api.Problem) {
			return agentstore.Sandbox{}, false, nil
		}
	}},
	{"steps", func(h *agents.Handler) { h.DesktopSteps = true }},
	{"text", func(h *agents.Handler) { h.DesktopText = true }},
	{"choose_file", func(h *agents.Handler) { h.DesktopChooseFile = true }},
	{"help", func(h *agents.Handler) { h.DesktopHelp = true }},
	{"type_secret", func(h *agents.Handler) { h.DesktopTypeSecret = true }},
	{"sandbox", func(h *agents.Handler) {
		h.ExecOpen = func(context.Context, state.Account, agentstore.ExecOpen, agentstore.SandboxTaskCall) (agentstore.Sandbox, bool, *api.Problem) {
			return agentstore.Sandbox{}, false, nil
		}
	}},
	{"pipeline", func(h *agents.Handler) { h.PipelineToolEnabled = true }},
	{"task", func(h *agents.Handler) { h.TaskToolEnabled = true }},
}

// toolsetManifest is the manifest a control plane with the named switches
// on serves.
func toolsetManifest(t *testing.T, on ...string) []byte {
	t.Helper()
	f, _ := newToolFixture(t)
	for _, name := range on {
		found := false
		for _, sw := range toolsetSwitches {
			if sw.name == name {
				sw.set(f.h)
				found = true
			}
		}
		if !found {
			t.Fatalf("no toolset switch %q", name)
		}
	}
	w := httptest.NewRecorder()
	f.h.Toolset(w, httptest.NewRequest(http.MethodGet, "/v1/agent-tools/.well-known/rap-toolset", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("toolset with %v = %d %s", on, w.Code, w.Body)
	}
	return w.Body.Bytes()
}

// subsets are every subset of names, each in names' order.
func subsets(names []string) [][]string {
	out := [][]string{nil}
	for _, name := range names {
		for _, s := range out[:len(out):len(out)] {
			out = append(out, append(append([]string(nil), s...), name))
		}
	}
	return out
}

func allToolsetSwitches() []string {
	var all []string
	for _, sw := range toolsetSwitches {
		all = append(all, sw.name)
	}
	return all
}

// The manifest with every switch off, and with every switch on, is the
// checked-in file.
func TestToolsetManifestGolden(t *testing.T) {
	for name, on := range map[string][]string{"default": nil, "all": allToolsetSwitches()} {
		t.Run(name, func(t *testing.T) {
			// Indented, so a diff reads; TestToolsetManifestVariants pins
			// the served bytes.
			var indented bytes.Buffer
			if err := json.Indent(&indented, toolsetManifest(t, on...), "", "  "); err != nil {
				t.Fatal(err)
			}
			got := indented.Bytes()
			path := filepath.Join(toolsetGoldenDir, name+".json")
			if os.Getenv("UPDATE_RAP_TOOLSET_GOLDEN") == "1" {
				if err := os.MkdirAll(toolsetGoldenDir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("the manifest with %v on is not %s (%d bytes, want %d); if the change is meant, rerun with UPDATE_RAP_TOOLSET_GOLDEN=1 and review the diff",
					on, path, len(got), len(want))
			}
		})
	}
}

// The served bytes are pinned as the manifest's SHA-256, with each tool's
// switches in every combination: gregale_browser's two, gregale_desktop's
// five, the tools a switch lists, and every switch at once. A tool's
// switches change only that tool, so other combinations across tools add
// nothing.
func TestToolsetManifestVariants(t *testing.T) {
	variants := subsets([]string{"extract", "form"})
	for _, s := range subsets([]string{"steps", "text", "choose_file", "help", "type_secret"}) {
		variants = append(variants, append([]string{"desktop"}, s...))
	}
	variants = append(variants, []string{"sandbox"}, []string{"pipeline"}, []string{"task"}, allToolsetSwitches())

	var lines strings.Builder
	for _, on := range variants {
		sum := sha256.Sum256(toolsetManifest(t, on...))
		fmt.Fprintf(&lines, "%s  %s\n", hex.EncodeToString(sum[:]), cmp.Or(strings.Join(on, "+"), "default"))
	}
	path := filepath.Join(toolsetGoldenDir, "variants.sha256")
	if os.Getenv("UPDATE_RAP_TOOLSET_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(lines.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wantLines := strings.Split(strings.TrimSuffix(string(want), "\n"), "\n")
	gotLines := strings.Split(strings.TrimSuffix(lines.String(), "\n"), "\n")
	if len(gotLines) != len(wantLines) {
		t.Fatalf("%d variants, %s has %d", len(gotLines), path, len(wantLines))
	}
	for i, got := range gotLines {
		if got != wantLines[i] {
			t.Errorf("the manifest changed with these switches on:\n got %s\nwant %s", got, wantLines[i])
		}
	}
}
