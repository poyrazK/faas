// adr: 20261223080000
package agentd_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

func TestRunKeepsItsWorkspaceForAFollowUp(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	fake := &fakeSchedd{workspace: []byte("the archive")}
	backend, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	temp := t.TempDir()
	replica := newAgentd(t, store, fake).WithWorkspaces(&agentd.Workspaces{Store: store, Storage: backend, TempDir: temp})
	step := func(a *agentd.Agentd) {
		t.Helper()
		if claimed, err := a.ClaimOnce(ctx); err != nil || !claimed {
			t.Fatalf("claim %v %v", claimed, err)
		}
		if left, _ := os.ReadDir(temp); len(left) != 0 {
			t.Errorf("the spool was left behind: %v", left)
		}
	}
	id := queueRun(t, store, "ok")
	if _, err := pool.Exec(ctx, `UPDATE agent_versions SET keep_workspace=true`); err != nil {
		t.Fatal(err)
	}
	step(replica)
	run := runState(t, store, id)
	if run.State != agentstore.StateSucceeded || run.Workspace == nil || !run.Workspace.Kept || run.Workspace.Bytes != int64(len(fake.workspace)) {
		t.Fatalf("run %+v workspace %+v", run, run.Workspace)
	}
	if out, err := store.RunOutputs(ctx, account, id); err != nil || strings.Contains(out.LogTail, "archive") {
		t.Errorf("the workspace reached the log: %q %v", out.LogTail, err)
	}
	object, err := backend.Get(ctx, agentrunproto.WorkspaceImageKey(account, id))
	if err != nil {
		t.Fatal(err)
	}
	image, err := io.ReadAll(object)
	_ = object.Close()
	if err != nil {
		t.Fatal(err)
	}

	prompt := "go on"
	follow := func() string {
		t.Helper()
		next, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: "ok", Trigger: "api", Prompt: &prompt, ContinueFrom: id,
			Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		return next.ID
	}
	// The follow-up's input drive holds the archive its request names. A
	// guest whose archive does not match its digest keeps nothing.
	fake.badWorkspace = true
	second := follow()
	step(replica)
	if r := runState(t, store, second); r.State != agentstore.StateSucceeded || r.ContinuedFrom != id || r.Workspace == nil || r.Workspace.Kept {
		t.Errorf("follow-up %+v workspace %+v", r, r.Workspace)
	}
	if !fake.run.ValidInputKey(fake.start.GetInputKey(), account) || fake.run.Restore == nil || fake.run.Env["GREGALE_CONTINUED_FROM"] != id {
		t.Fatalf("follow-up request %+v key %q", fake.run, fake.start.GetInputKey())
	}
	archive, err := agentrunproto.OpenInputArchive(bytes.NewReader(image), *fake.run.Restore)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(archive); !bytes.Equal(got, fake.workspace) {
		t.Errorf("restored %q", got)
	}

	// A replica that cannot restore one fails the run and boots nothing.
	third := follow()
	step(newAgentd(t, store, fake))
	if r := runState(t, store, third); r.State != agentstore.StateFailed || r.OutcomeCode != "workspace_unavailable" || r.RunningAt != nil {
		t.Errorf("without workspaces %+v", r)
	}

	if _, err := pool.Exec(ctx, `UPDATE agent_run_workspaces SET expires_at=now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if err := replica.PruneWorkspacesOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Get(ctx, agentrunproto.WorkspaceImageKey(account, id)); !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the expired object is still there: %v", err)
	}
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_run_workspaces`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d records left: %v", rows, err)
	}
}
