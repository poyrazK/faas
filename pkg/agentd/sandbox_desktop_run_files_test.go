package agentd_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// filesRunStore is browserRunStore whose actions have IDs and whose runs
// keep files.
type filesRunStore struct {
	*browserRunStore
	// gone is a run cancelled while its files were stored.
	gone bool
	// listed is a run that another worker ended with the same files.
	listed bool
	// folder counts the runs told that downloads are not kept.
	folder int
	lost   []agentstore.LostSandboxDesktopRunFiles
	// failures is how many tries at the run's files fail first.
	failures int
	keys     []string
	ended    []agentstore.SandboxDesktopRunFiles
	due      map[string][]string
	swept    []string
}

func (f *filesRunStore) CreateSandboxAPIAction(ctx context.Context, accountID, sessionID, kind string, args agentstore.SandboxActionArgs,
	key string, maxActions int) (agentstore.SandboxAction, bool, error) {
	if kind == api.SandboxDesktopActionRunFiles {
		f.keys = append(f.keys, key)
		if len(f.keys) <= f.failures {
			return agentstore.SandboxAction{}, false, errors.New("the session is resuming")
		}
	}
	a, existing, err := f.browserRunStore.CreateSandboxAPIAction(ctx, accountID, sessionID, kind, args, key, maxActions)
	a.ID = "action"
	return a, existing, err
}

func (f *filesRunStore) EndHeldSandboxDesktopRun(_ context.Context, _ string, files agentstore.SandboxDesktopRunFiles) (bool, error) {
	f.ended = append(f.ended, files)
	return !f.gone, nil
}

func (f *filesRunStore) SandboxDesktopRunKeepsFiles(context.Context, string) (bool, error) {
	return f.listed, nil
}

func (f *filesRunStore) KeepSandboxDesktopRunFilesInFolder(context.Context, string) error {
	f.folder++
	return nil
}

func (f *filesRunStore) LostSandboxDesktopRunFiles(context.Context, time.Duration, int) ([]agentstore.LostSandboxDesktopRunFiles, error) {
	return f.lost, nil
}

func (f *filesRunStore) ExpiredSandboxDesktopRunFiles(context.Context, time.Duration, int) (map[string][]string, error) {
	return f.due, nil
}

func (f *filesRunStore) MarkSandboxDesktopRunFilesDeleted(_ context.Context, runID string) error {
	f.swept = append(f.swept, runID)
	return nil
}

func filesRun(ending bool, steps int) agentstore.ActingSandboxDesktopRun {
	return agentstore.ActingSandboxDesktopRun{ID: "run", SessionID: "sbx", State: api.SandboxDesktopRunActing, Steps: steps, MaxSteps: 5,
		FilesMode: api.SandboxDesktopRunFilesDownloads, Ending: ending,
		Content: json.RawMessage(`[{"type":"tool_use","id":"t1","name":"screenshot","toolset_name":"computer","input":{}}]`)}
}

func workFilesRun(t *testing.T, store *filesRunStore, r agentstore.ActingSandboxDesktopRun, objects storage.StorageBackend) {
	t.Helper()
	s := agentd.New(nil, nil, agentd.Config{}, nil).NewSandboxes(nil, nil, agentd.SandboxConfig{DesktopRuns: true, Workspaces: objects})
	agentd.WorkBrowserRun(t.Context(), s, store, agentstore.SandboxClaim{ID: "sbx", AccountID: "acct", Plan: string(api.PlanPro),
		DesktopResolution: "1280x800"}, r)
}

// adr: 20261215080439 amendment 8 — the output folder is made once, before
// the run's first action, and a run that is only having its files stored
// runs no more of the model's calls.
func TestDesktopRunMakesItsOutputFolder(t *testing.T) {
	store := &filesRunStore{browserRunStore: &browserRunStore{}}
	workFilesRun(t, store, filesRun(false, 1), nil)
	if len(store.kinds) < 2 || store.kinds[0] != api.SandboxDesktopActionRunFiles || store.args[0].Text != api.SandboxDesktopRunFilesPrepareDownloads ||
		store.kinds[1] != "desktop_screenshot" {
		t.Fatalf("the first turn ran %q %+v", store.kinds, store.args)
	}
	later := &filesRunStore{browserRunStore: &browserRunStore{}}
	workFilesRun(t, later, filesRun(false, 2), nil)
	if slices.Contains(later.kinds, api.SandboxDesktopActionRunFiles) {
		t.Errorf("the second turn made the folder again: %q", later.kinds)
	}
	none := &filesRunStore{browserRunStore: &browserRunStore{}}
	run := filesRun(false, 1)
	run.FilesMode = ""
	workFilesRun(t, none, run, nil)
	if slices.Contains(none.kinds, api.SandboxDesktopActionRunFiles) {
		t.Errorf("a run without files made a folder: %q", none.kinds)
	}
	// A session that is resuming is tried again, as another action.
	resuming := &filesRunStore{browserRunStore: &browserRunStore{}, failures: 1}
	workFilesRun(t, resuming, filesRun(false, 1), nil)
	if len(resuming.keys) != 2 || resuming.keys[0] == resuming.keys[1] || resuming.folder != 0 {
		t.Errorf("a resuming session was tried as %q, %d told", resuming.keys, resuming.folder)
	}
	// A folder that cannot be made does not end the run, but its model is no
	// longer told that downloads land there.
	broken := &filesRunStore{browserRunStore: &browserRunStore{failing: map[string]bool{api.SandboxDesktopActionRunFiles: true}}}
	workFilesRun(t, broken, filesRun(false, 1), nil)
	if broken.failCode != "" || !broken.done || broken.folder != 1 || len(broken.keys) != 3 {
		t.Errorf("without its folder the run failed %q (turn done %t)", broken.failCode, broken.done)
	}
}

func TestDesktopRunEndsWithItsFiles(t *testing.T) {
	const collected = `{"files":[{"n":1,"name":"leads.csv","size":9,"sha256":"sha256:aa"},{"n":2,"name":"../x","size":1,"sha256":"sha256:bb"}],"left_out":2}`
	key := storagekey.SandboxRunFile("acct", "sbx", "action", 1)
	objects := func() storage.StorageBackend {
		b, err := storage.NewLocalStorageBackend(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Put(t.Context(), key, strings.NewReader("name\nAda\n")); err != nil {
			t.Fatal(err)
		}
		return b
	}
	kept := func(b storage.StorageBackend) bool {
		r, err := b.Get(t.Context(), key)
		if err == nil {
			_ = r.Close()
		} else if !errors.Is(err, storage.ErrNotFound) {
			t.Fatal(err)
		}
		return err == nil
	}
	outputs := map[string]string{api.SandboxDesktopActionRunFiles: collected}

	store, b := &filesRunStore{browserRunStore: &browserRunStore{outputs: outputs}}, objects()
	workFilesRun(t, store, filesRun(true, 1), b)
	if !slices.Equal(store.kinds, []string{api.SandboxDesktopActionRunFiles}) || store.args[0].Text != api.SandboxDesktopRunFilesCollect || len(store.ended) != 1 {
		t.Fatalf("an ending run ran %q %+v and ended %d times", store.kinds, store.args, len(store.ended))
	}
	got := store.ended[0]
	want := agentstore.SandboxDesktopRunFile{Name: "leads.csv", Size: 9, SHA256: "sha256:aa", Key: key}
	if got.Error != "" || got.LeftOut != 3 || len(got.Kept) != 1 || got.Kept[0] != want || !kept(b) {
		t.Errorf("ended with %+v", got)
	}

	// Cancelled meanwhile: no run lists the file, so it goes.
	gone, b := &filesRunStore{browserRunStore: &browserRunStore{outputs: outputs}, gone: true}, objects()
	workFilesRun(t, gone, filesRun(true, 1), b)
	if kept(b) {
		t.Error("a cancelled run's file is still stored")
	}

	// Another worker ended the run with this same action's files: they stay.
	twice, b := &filesRunStore{browserRunStore: &browserRunStore{outputs: outputs}, gone: true, listed: true}, objects()
	workFilesRun(t, twice, filesRun(true, 1), b)
	if !kept(b) {
		t.Error("a second worker deleted the files the run lists")
	}

	// Files that cannot be stored end the run all the same, and say why.
	failing := &filesRunStore{browserRunStore: &browserRunStore{outputs: map[string]string{api.SandboxDesktopActionRunFiles: "the files could not be stored"},
		failing: map[string]bool{api.SandboxDesktopActionRunFiles: true}}}
	workFilesRun(t, failing, filesRun(true, 1), objects())
	if len(failing.ended) != 1 || len(failing.ended[0].Kept) != 0 || !strings.Contains(failing.ended[0].Error, "could not be stored") || failing.failCode != "" {
		t.Errorf("ended with %+v, failed %q", failing.ended, failing.failCode)
	}
}

// adr: 20261215080439 amendment 8 — what a collect stored for a run that ended
// without its answer goes, whichever of its keys were used.
func TestSweepDeletesFilesNoRunLists(t *testing.T) {
	b, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{storagekey.SandboxRunFile("acct", "sbx", "action", 1), storagekey.SandboxRunFile("acct", "sbx", "action", api.SandboxDesktopRunFilesMax),
		storagekey.SandboxRunFile("acct", "sbx", "other", 1)}
	for _, key := range keys {
		if err := b.Put(t.Context(), key, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	store := &filesRunStore{browserRunStore: &browserRunStore{},
		lost: []agentstore.LostSandboxDesktopRunFiles{{RunID: "run", AccountID: "acct", SessionID: "sbx", ActionID: "action"}}}
	s := agentd.New(nil, nil, agentd.Config{}, nil).NewSandboxes(nil, nil, agentd.SandboxConfig{DesktopRuns: true, Workspaces: b})
	if err := agentd.SweepLostDesktopRunFiles(t.Context(), s, store); err != nil || !slices.Equal(store.swept, []string{"run"}) {
		t.Fatalf("swept %q, %v", store.swept, err)
	}
	for i, key := range keys {
		r, err := b.Get(t.Context(), key)
		if err == nil {
			_ = r.Close()
		}
		if gone := errors.Is(err, storage.ErrNotFound); gone != (i < 2) {
			t.Errorf("%s: %v", key, err)
		}
	}
}
