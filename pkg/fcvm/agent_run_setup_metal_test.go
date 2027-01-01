//go:build metal

// adr: 20261231150500 §5 — a run finds its setup's packages in the checkout
// and the home, may change them, and returns and keeps only its own files. A
// run that continues it gets the same packages back under those files.
package fcvm

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalAgentRunSetup(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	files := map[string]string{
		"repo/node_modules/left/index.js":  "left\n",
		"repo/node_modules/right/index.js": "right\n",
		"repo/README.md":                   "the setup's\n", // the commit's file wins
		"home/.cache/tool/pkg":             "cached\n",
	}
	for i := range 2000 {
		files[fmt.Sprintf("repo/node_modules/many/d%d/f%d.js", i/100, i)] = strings.Repeat("x", 4096)
	}
	setup := metalContextImage(t, "agent-setup", files)
	before := fileSHA256(t, setup)
	r := workspaceRunner{m: NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil),
		base: base, layer: agentRunLayer(t), setup: setup}
	input, checkout := metalInputImage(t)

	req := workspaceRequest(60, nil, "sh", "-c", `set -e
cd /input/repo
echo "readme=$(cat README.md) left=$(cat node_modules/left/index.js) cached=$(cat ~/.cache/tool/pkg) many=$(ls node_modules/many | wc -l)"
echo "owner=$(stat -c %u . README.md node_modules/left/index.js ~ ~/.cache | tr '\n' /)"
echo "used=$(du -sk node_modules | cut -f1)"
echo patched > node_modules/left/index.js
rm -r node_modules/right
echo changed > README.md
mkdir src && echo new > src/new.js
echo ok > /work/output/result.txt`)
	req.Checkout, req.Setup = &checkout, true
	req.Changes = &agentrunproto.Changes{MaxFiles: 20, MaxBytes: 1 << 20}
	first := r.run(t, "agent-setup-a", req, input, nil, nil)
	first.requireKept(t, agentrunproto.StatusSucceeded)
	for _, want := range []string{"readme=hello repo", "left=left", "cached=cached", "many=20", "owner=1000/1000/1000/1000/1000/"} {
		if !strings.Contains(string(first.Stdout), want) {
			t.Errorf("first run lacks %q:\n%s", want, first.Stdout)
		}
	}
	// Two files of packages are the run's own, out of 8 MB.
	if first.Workspace.Bytes > 64<<10 {
		t.Errorf("the kept workspace has %d bytes: the packages are in it", first.Workspace.Bytes)
	}
	var changes agentrunproto.RepositoryChanges
	for _, f := range first.Files {
		if f.Name == api.AgentRepositoryChangesFile {
			if err := json.Unmarshal(f.Content, &changes); err != nil {
				t.Fatal(err)
			}
		}
	}
	// This repository ignores nothing, so the edited package file is a change.
	var changed []string
	for _, c := range changes.Files {
		changed = append(changed, c.Path)
		if c.Deleted {
			t.Errorf("%s was not deleted", c.Path)
		}
	}
	if got := strings.Join(changed, " "); got != "README.md node_modules/left/index.js src/new.js" {
		t.Errorf("changes %q (%s)", got, changes.Error)
	}

	again := workspaceRequest(60, nil, "sh", "-c", `set -e
cd /input/repo
echo "readme=$(cat README.md) left=$(cat node_modules/left/index.js) right=$(cat node_modules/right/index.js) new=$(cat src/new.js) cached=$(cat ~/.cache/tool/pkg)"
echo more >> node_modules/left/index.js`)
	again.Setup = true
	second := r.run(t, "agent-setup-b", again, first.continueFrom(t, &again), nil, nil)
	second.requireKept(t, agentrunproto.StatusSucceeded)
	// A package the earlier run deleted comes back: a known limit.
	for _, want := range []string{"readme=changed", "left=patched", "right=right", "new=new", "cached=cached"} {
		if !strings.Contains(string(second.Stdout), want) {
			t.Errorf("continued run lacks %q:\n%s", want, second.Stdout)
		}
	}
	if fileSHA256(t, setup) != before {
		t.Error("a run changed the setup image")
	}
}
