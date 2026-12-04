// adr: 20261124075005 amendment 10 — desktop_profile goes with preset
// desktop where desktop profiles are on, within the plan, read_write by
// default and never beside browser_profile; a name another kind holds, a
// second writer or a profile being deleted is refused in desktop terms;
// desktop profiles list and delete apart from browser profiles.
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

func (f *fakeStore) Profiles(_ context.Context, accountID, kind string, limit int) ([]agentstore.BrowserProfile, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if accountID != account || kind != agentstore.ProfileKindDesktop {
		return nil, nil
	}
	return f.desktopProfiles[:min(limit, len(f.desktopProfiles))], nil
}

func (f *fakeStore) DeleteProfile(_ context.Context, accountID, kind, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, p := range f.desktopProfiles {
		if accountID == account && kind == agentstore.ProfileKindDesktop && p.Name == name {
			if p.InUseBy != "" {
				return &agentstore.ProfileError{Kind: kind, Err: &agentstore.BrowserProfileInUseError{SessionID: p.InUseBy}}
			}
			f.desktopProfiles = append(f.desktopProfiles[:i:i], f.desktopProfiles[i+1:]...)
			return nil
		}
	}
	return agentstore.ErrNotFound
}

func TestCreateWithDesktopProfile(t *testing.T) {
	f := newFixture(t)
	f.h.DesktopBase = true
	var p api.Problem
	body := `{"preset":"desktop","desktop_profile":{"name":"work"}}`
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("desktop profiles switched off = %d %q", code, p.Code)
	}
	f.h.DesktopProfiles = true
	f.h.Browser, f.h.BrowserProfiles = true, true
	for name, tc := range map[string]struct {
		body string
		code string
	}{
		"not a desktop": {`{"preset":"codex","desktop_profile":{"name":"work"}}`, api.CodeValidation},
		"a bad name":    {`{"preset":"desktop","desktop_profile":{"name":"Work!"}}`, api.CodeValidation},
		"a bad mode":    {`{"preset":"desktop","desktop_profile":{"name":"work","mode":"rw"}}`, api.CodeValidation},
		"both kinds": {`{"preset":"codex","browser":true,"browser_profile":{"name":"shop"},"desktop_profile":{"name":"work"}}`,
			api.CodeValidation},
	} {
		p = api.Problem{}
		if _ = f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", tc.body, "", &p); p.Code != tc.code {
			t.Errorf("%s: %q, want %q", name, p.Code, tc.code)
		}
	}
	if _, code := f.create(t, pro(), body); code != http.StatusCreated {
		t.Fatalf("create with a desktop profile = %d", code)
	}
	if c := f.store.admitted.BrowserProfile; c == nil || c.Name != "work" || c.Mode != api.SandboxBrowserProfileReadWrite ||
		c.Kind != agentstore.ProfileKindDesktop || c.Max != api.SandboxDesktopProfilesMax[api.PlanPro.PlanIndex()] {
		t.Fatalf("admitted profile %+v", c)
	}
	for name, tc := range map[string]struct {
		err  error
		code string
	}{
		"a second writer":  {&agentstore.BrowserProfileInUseError{SessionID: "sbx-1"}, api.CodeDesktopProfileInUse},
		"a browser's name": {&agentstore.ProfileKindError{Kind: agentstore.ProfileKindBrowser}, api.CodeDesktopProfileInUse},
		"being deleted":    {agentstore.ErrBrowserProfileDeleting, api.CodeDesktopProfileInUse},
	} {
		f.store.err = &agentstore.ProfileError{Kind: agentstore.ProfileKindDesktop, Err: tc.err}
		p = api.Problem{}
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code != http.StatusConflict || p.Code != tc.code {
			t.Errorf("%s = %d %q, want 409 %q", name, code, p.Code, tc.code)
		}
	}
}

func TestDesktopProfileRoutes(t *testing.T) {
	f := newFixture(t)
	f.store.profiles = []agentstore.BrowserProfile{{Name: "shop", Bytes: 20}}
	f.store.desktopProfiles = []agentstore.BrowserProfile{{Name: "home", Bytes: 10, InUseBy: "sbx-1"}, {Name: "work", Bytes: 30}}
	call := func(h func(http.ResponseWriter, *http.Request, state.Account), method, name string, out any) int {
		r := httptest.NewRequest(method, "/v1/desktop-profiles/"+name, nil)
		r.SetPathValue("name", name)
		w := httptest.NewRecorder()
		h(w, r, pro())
		_ = decode(w.Body.Bytes(), out)
		return w.Code
	}
	var p api.Problem
	if call(f.h.ListDesktopProfiles, http.MethodGet, "", &p); p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("switched off = %q", p.Code)
	}
	f.h.DesktopProfiles = true
	var list api.SandboxDesktopProfileList
	if code := call(f.h.ListDesktopProfiles, http.MethodGet, "", &list); code != http.StatusOK || len(list.Items) != 2 ||
		list.Items[0].Name != "home" || list.Items[0].InUseBy != "sbx-1" || list.Items[1].Bytes != 30 {
		t.Fatalf("list = %d %+v", code, list)
	}
	p = api.Problem{}
	if code := call(f.h.DeleteDesktopProfile, http.MethodDelete, "home", &p); code != http.StatusConflict || p.Code != api.CodeDesktopProfileInUse {
		t.Fatalf("delete a held profile = %d %q", code, p.Code)
	}
	p = api.Problem{}
	if code := call(f.h.DeleteDesktopProfile, http.MethodDelete, "shop", &p); code != http.StatusNotFound || p.Code != api.CodeDesktopProfileNotFound {
		t.Fatalf("delete a browser profile's name = %d %q", code, p.Code)
	}
	if code := call(f.h.DeleteDesktopProfile, http.MethodDelete, "work", nil); code != http.StatusNoContent || len(f.store.desktopProfiles) != 1 {
		t.Fatalf("delete = %d, left %+v", code, f.store.desktopProfiles)
	}
}
