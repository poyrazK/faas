// adr: 20261128180713 §2 — browser_profile goes with a browser session
// where profiles are on, within the plan, read_write by default; profiles
// list by name and delete only when no live session holds them.
package sandboxes_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) BrowserProfiles(_ context.Context, accountID string, limit int) ([]agentstore.BrowserProfile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if accountID != account {
		return f.orgProfiles[accountID], nil
	}
	return f.profiles[:min(limit, len(f.profiles))], nil
}

func (f *fakeStore) DeleteBrowserProfile(_ context.Context, accountID, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, p := range f.orgProfiles[accountID] {
		if p.Name == name {
			f.orgProfiles[accountID] = append(f.orgProfiles[accountID][:i:i], f.orgProfiles[accountID][i+1:]...)
			return nil
		}
	}
	for i, p := range f.profiles {
		if accountID == account && p.Name == name {
			if p.InUseBy != "" {
				return &agentstore.BrowserProfileInUseError{SessionID: p.InUseBy}
			}
			f.profiles = append(f.profiles[:i:i], f.profiles[i+1:]...)
			return nil
		}
	}
	return agentstore.ErrNotFound
}

func TestCreateWithBrowserProfile(t *testing.T) {
	f := newFixture(t)
	f.h.Browser = true
	var p api.Problem
	body := `{"preset":"codex","browser":true,"browser_profile":{"name":"shop"}}`
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("profiles switched off = %d %q", code, p.Code)
	}
	f.h.BrowserProfiles = true
	for name, tc := range map[string]struct {
		acct state.Account
		body string
		code string
	}{
		"no browser":    {pro(), `{"preset":"codex","browser_profile":{"name":"shop"}}`, api.CodeValidation},
		"a bad name":    {pro(), `{"preset":"codex","browser":true,"browser_profile":{"name":"Shop!"}}`, api.CodeValidation},
		"a bad mode":    {pro(), `{"preset":"codex","browser":true,"browser_profile":{"name":"shop","mode":"rw"}}`, api.CodeValidation},
		"an empty name": {pro(), `{"preset":"codex","browser":true,"browser_profile":{"name":""}}`, api.CodeValidation},
	} {
		if _ = f.call(t, f.h.Create, tc.acct, http.MethodPost, "/v1/sandboxes", tc.body, "", &p); p.Code != tc.code {
			t.Errorf("%s: %q, want %q", name, p.Code, tc.code)
		}
	}
	if _, code := f.create(t, pro(), body); code != http.StatusCreated {
		t.Fatalf("create with a profile = %d", code)
	}
	if c := f.store.admitted.BrowserProfile; c == nil || c.Name != "shop" || c.Mode != api.SandboxBrowserProfileReadWrite ||
		c.Max != api.SandboxBrowserProfilesMax[api.PlanPro.PlanIndex()] {
		t.Fatalf("admitted profile %+v", c)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","browser":true,"browser_profile":{"name":"shop","mode":"read_only"}}`); code != http.StatusCreated ||
		f.store.admitted.BrowserProfile.Mode != api.SandboxBrowserProfileReadOnly {
		t.Fatalf("read_only = %d %+v", code, f.store.admitted.BrowserProfile)
	}
	f.store.err = &agentstore.BrowserProfileInUseError{SessionID: "sbx-1"}
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code != http.StatusConflict ||
		p.Code != api.CodeBrowserProfileInUse {
		t.Fatalf("a second writer = %d %q", code, p.Code)
	}
}

func TestBrowserProfileRoutes(t *testing.T) {
	f := newFixture(t)
	f.store.profiles = []agentstore.BrowserProfile{{Name: "bank", Bytes: 10, InUseBy: "sbx-1"}, {Name: "shop", Bytes: 20}}
	call := func(h func(http.ResponseWriter, *http.Request, state.Account), method, name string, out any) int {
		r := httptest.NewRequest(method, "/v1/browser-profiles/"+name, nil)
		r.SetPathValue("name", name)
		w := httptest.NewRecorder()
		h(w, r, pro())
		_ = decode(w.Body.Bytes(), out)
		return w.Code
	}
	var p api.Problem
	if call(f.h.ListBrowserProfiles, http.MethodGet, "", &p); p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("switched off = %q", p.Code)
	}
	f.h.BrowserProfiles = true
	var list api.SandboxBrowserProfileList
	if code := call(f.h.ListBrowserProfiles, http.MethodGet, "", &list); code != http.StatusOK || len(list.Items) != 2 ||
		list.Items[0].InUseBy != "sbx-1" || list.Items[1].Bytes != 20 {
		t.Fatalf("list = %d %+v", code, list)
	}
	p = api.Problem{}
	if code := call(f.h.DeleteBrowserProfile, http.MethodDelete, "bank", &p); code != http.StatusConflict || p.Code != api.CodeBrowserProfileInUse {
		t.Fatalf("delete a held profile = %d %q", code, p.Code)
	}
	if code := call(f.h.DeleteBrowserProfile, http.MethodDelete, "shop", nil); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	p = api.Problem{}
	if code := call(f.h.DeleteBrowserProfile, http.MethodDelete, "shop", &p); code != http.StatusNotFound || p.Code != api.CodeBrowserProfileNotFound {
		t.Fatalf("delete twice = %d %q", code, p.Code)
	}
}
