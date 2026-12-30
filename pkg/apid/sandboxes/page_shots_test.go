package sandboxes_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// pageShotStore finishes each action at once.
type pageShotStore struct {
	*fakeStore
	files storage.StorageBackend
	kinds []string
}

func (f *pageShotStore) CreateSandboxAPIAction(ctx context.Context, accountID, sessionID, kind string, args agentstore.SandboxActionArgs,
	key string, maxActions int) (agentstore.SandboxAction, bool, error) {
	a, existing, err := f.fakeStore.CreateSandboxAPIAction(ctx, accountID, sessionID, kind, args, key, maxActions)
	if err != nil {
		return a, existing, err
	}
	f.kinds = append(f.kinds, kind)
	exit := 0
	res := agentstore.SandboxActionResult{Kind: kind, Args: args, State: agentstore.SandboxActionDone, ExitCode: &exit,
		Output: []byte(`{"url":"https://shop.example.com/home","status":200}`)}
	if strings.Contains(args.URL, "broken") {
		exit = 1
	}
	if args.Screenshot && args.FullPage {
		shot := fmt.Sprintf("jpeg %d", a.Seq)
		if err := f.files.Put(ctx, shot, strings.NewReader(shot)); err != nil {
			return a, false, err
		}
		res.Screenshot = agentstore.SandboxScreenshot{Key: shot, Bytes: int64(len(shot))}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.actionResults == nil {
		f.actionResults = map[string]agentstore.SandboxActionResult{}
	}
	f.actionResults[fmt.Sprintf("%s/%d", sessionID, a.Seq)] = res
	return a, false, nil
}

// adr: 20261229210000
func TestShootPages(t *testing.T) {
	f := newFixture(t)
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := &pageShotStore{fakeStore: f.store, files: files}
	f.h.Store, f.h.Files = store, files
	ctx := context.Background()
	if _, p := f.h.ShootPages(ctx, pro(), 1280, []string{"https://shop.example.com/"}); p == nil || p.Status != http.StatusServiceUnavailable || f.h.PageShotsReady() {
		t.Fatalf("without browsers = %+v", p)
	}
	f.h.Browser, f.h.WebNetwork, f.h.BrowserActions = true, true, true
	shots, p := f.h.ShootPages(ctx, pro(), 390, []string{"https://shop.example.com/", "https://shop.example.com/broken"})
	if p != nil || len(shots) != 2 || shots[0].Status != 200 || shots[0].URL != "https://shop.example.com/home" || string(shots[0].Picture) != "jpeg 2" ||
		shots[1].Problem == "" || shots[1].Picture != nil {
		t.Fatalf("shots = %+v, %+v", shots, p)
	}
	if got := strings.Join(store.kinds, " "); got != "navigate wait navigate" {
		t.Errorf("actions = %s", got)
	}
	a := f.store.admitted
	if !a.Browser || a.NetworkMode != api.SandboxNetworkWeb || len(a.Ports) != 0 || a.LifetimeSec != api.VisualCheckTimeoutSecs {
		t.Errorf("admitted %+v", a)
	}
	if sb := f.store.sessions[0]; sb.CloseRequestedAt == nil && !agentstore.SandboxTerminal(sb.State) {
		t.Errorf("the session was left open: %+v", sb)
	}
	// The account's spend cap applies, as it pays for the browser.
	f.h.BudgetExhausted = func(context.Context, state.Account) *api.Problem { return api.ErrValidation("over budget") }
	if _, p := f.h.ShootPages(ctx, pro(), 1280, []string{"https://shop.example.com/"}); p == nil || p.Detail != "over budget" || len(f.store.sessions) != 1 {
		t.Fatalf("over budget = %+v, %d sessions", p, len(f.store.sessions))
	}
}
