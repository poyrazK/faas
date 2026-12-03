// adr: 20261202083459 §3 — an account binds its own notification channels
// to CAPTCHA alerts by name; an unknown name is refused, a deleted channel
// drops out of the list, and an empty list unbinds all.
package sandboxes_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (f *fakeStore) SandboxBrowserChallengeChannelIDs(_ context.Context, accountID string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.challengeChannels[accountID]...), nil
}

func (f *fakeStore) SetSandboxBrowserChallengeChannels(_ context.Context, accountID string, ids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.challengeChannels == nil {
		f.challengeChannels = map[string][]string{}
	}
	f.challengeChannels[accountID] = append([]string(nil), ids...)
	return nil
}

type fakeChannelList map[string][]state.NotificationChannel

func (f fakeChannelList) ListNotificationChannels(_ context.Context, accountID string) ([]state.NotificationChannel, error) {
	return f[accountID], nil
}

func TestChallengeChannels(t *testing.T) {
	f := newFixture(t)
	f.h.Browser = true
	channels := fakeChannelList{account: {{ID: "ch-1", Name: "ops-slack", Kind: "slack"}, {ID: "ch-2", Name: "oncall", Kind: "pagerduty"}}}
	f.h.Channels = channels
	var view api.SandboxBrowserChallengeChannelsView
	if code := f.call(t, f.h.PutChallengeChannels, pro(), http.MethodPut, "/v1/sandbox-browser-challenge-channels",
		`{"channels":["ops-slack","oncall","ops-slack"]}`, "", &view); code != http.StatusOK || len(view.Channels) != 2 ||
		view.Channels[0] != (api.SandboxBrowserChallengeChannel{Name: "ops-slack", Kind: "slack"}) {
		t.Fatalf("put = %d %+v", code, view)
	}
	if got := f.store.challengeChannels[account]; len(got) != 2 || got[0] != "ch-1" || got[1] != "ch-2" {
		t.Fatalf("bound %v", got)
	}
	for _, body := range []string{`{}`, `{"channel":["ops-slack"]}`} {
		if code := f.call(t, f.h.PutChallengeChannels, pro(), http.MethodPut, "/v1/sandbox-browser-challenge-channels",
			body, "", nil); code < 400 || len(f.store.challengeChannels[account]) != 2 {
			t.Fatalf("%s = %d, bound %v; want a refusal that keeps the bindings", body, code, f.store.challengeChannels[account])
		}
	}
	if code := f.call(t, f.h.PutChallengeChannels, pro(), http.MethodPut, "/v1/sandbox-browser-challenge-channels",
		`{"channels":["nope"]}`, "", nil); code != api.ErrValidation("").Status || len(f.store.challengeChannels[account]) != 2 {
		t.Fatalf("unknown channel = %d", code)
	}
	// A deleted channel is no longer listed.
	channels[account] = channels[account][1:]
	view = api.SandboxBrowserChallengeChannelsView{}
	if code := f.call(t, f.h.GetChallengeChannels, pro(), http.MethodGet, "/v1/sandbox-browser-challenge-channels", "", "", &view); code != http.StatusOK ||
		len(view.Channels) != 1 || view.Channels[0].Name != "oncall" {
		t.Fatalf("get = %d %+v", code, view)
	}
	if code := f.call(t, f.h.PutChallengeChannels, pro(), http.MethodPut, "/v1/sandbox-browser-challenge-channels",
		`{"channels":[]}`, "", nil); code != http.StatusOK || len(f.store.challengeChannels[account]) != 0 {
		t.Fatalf("clear = %d", code)
	}
	f.h.Browser = false
	if code := f.call(t, f.h.GetChallengeChannels, pro(), http.MethodGet, "/v1/sandbox-browser-challenge-channels", "", "", nil); code < 400 {
		t.Fatalf("browser off = %d", code)
	}
}
