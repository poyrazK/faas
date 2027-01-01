// adr: 20270102090000 §1 — sessions start a template's version by tag or
// build id, a default tag decides what the plain name starts, and tags move.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	oldBuild  = "0b0e6a1c-2f6a-4c8e-9d43-000000000001"
	newBuild  = "0b0e6a1c-2f6a-4c8e-9d43-000000000002"
	goneBuild = "0b0e6a1c-2f6a-4c8e-9d43-000000000003"
)

func (f *fakeStore) SandboxTemplateBuilds(_ context.Context, _, name string, _ int) ([]agentstore.SandboxTemplateBuild, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.templateBuilds)
	for i := range out {
		for _, g := range f.templates[name].Tags {
			if g.BuildID == out[i].ID {
				out[i].Tags = append(out[i].Tags, g.Tag)
			}
		}
	}
	return out, nil
}

func (f *fakeStore) SandboxTemplateBuild(_ context.Context, _, name, version string) (agentstore.SandboxTemplateBuild, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id := f.templates[name].Tag(version); id != "" {
		version = id
	}
	for _, b := range f.templateBuilds {
		if b.ID == version {
			return b, nil
		}
	}
	return agentstore.SandboxTemplateBuild{}, agentstore.ErrTemplateVersionNotFound
}

func (f *fakeStore) SetSandboxTemplateTag(ctx context.Context, account, name, tag, buildID string, max int) error {
	b, err := f.SandboxTemplateBuild(ctx, account, name, buildID)
	if err != nil {
		return err
	}
	if !b.Available {
		return agentstore.ErrSandboxTemplateBuildUnavailable
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.templates[name]
	t.Tags = slices.DeleteFunc(slices.Clone(t.Tags), func(g agentstore.SandboxTemplateTag) bool { return g.Tag == tag })
	if len(t.Tags) >= max {
		return agentstore.ErrTemplateTagLimit
	}
	t.Tags = append(t.Tags, agentstore.SandboxTemplateTag{Tag: tag, BuildID: buildID, UpdatedAt: f.now()})
	f.templates[name] = t
	return nil
}

func (f *fakeStore) DeleteSandboxTemplateTag(_ context.Context, _, name, tag string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.templates[name]
	if t.Tag(tag) == "" {
		return agentstore.ErrTemplateVersionNotFound
	}
	t.Tags = slices.DeleteFunc(slices.Clone(t.Tags), func(g agentstore.SandboxTemplateTag) bool { return g.Tag == tag })
	f.templates[name] = t
	return nil
}

// builtTemplate is a template web with two builds to start and one deleted.
func builtTemplate(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.h.TemplateApps = (&templateApps{}).hooks()
	if code := f.named(t, f.h.PutTemplate, http.MethodPut, "web", `{"start_cmd":"serve-now"}`, nil); code != http.StatusCreated {
		t.Fatalf("put = %d", code)
	}
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	tpl := f.store.templates["web"]
	tpl.LiveDeploymentID, tpl.LiveRootfsKey = newBuild, "apps/sbt-x/new.ext4"
	f.store.templates["web"] = tpl
	f.store.templateBuilds = []agentstore.SandboxTemplateBuild{
		{ID: newBuild, Status: "live", Available: true, RootfsKey: "apps/sbt-x/new.ext4", CreatedAt: f.store.now()},
		{ID: oldBuild, Status: "superseded", Available: true, RootfsKey: "apps/sbt-x/old.ext4", CreatedAt: f.store.now(),
			SandboxTemplateSpec: agentstore.SandboxTemplateSpec{StartCmd: "serve-then", ReadyTimeoutSec: 30}},
		{ID: goneBuild, Status: "superseded", RootfsKey: "apps/sbt-x/gone.ext4", CreatedAt: f.store.now()},
	}
	return f
}

func (f *fixture) tag(t *testing.T, method, name, tag, body string, out any) int {
	t.Helper()
	h := f.h.PutTemplateTag
	if method == http.MethodDelete {
		h = f.h.DeleteTemplateTag
	}
	r := httptest.NewRequest(method, "/v1/sandbox-templates/"+name+"/tags/x", strings.NewReader(body))
	r.SetPathValue("name", name)
	r.SetPathValue("tag", tag)
	w := httptest.NewRecorder()
	h(w, r, pro())
	if out != nil {
		_ = json.Unmarshal(w.Body.Bytes(), out)
	}
	return w.Code
}

func TestTemplateTags(t *testing.T) {
	f := builtTemplate(t)
	var tag api.SandboxTemplateTag
	if code := f.tag(t, http.MethodPut, "web", "v1.0.0", `{"build_id":"`+oldBuild+`"}`, &tag); code != http.StatusOK || tag.BuildID != oldBuild || tag.Tag != "v1.0.0" {
		t.Fatalf("tag = %d %+v", code, tag)
	}
	// Without a build a tag names the newest finished one.
	if code := f.tag(t, http.MethodPut, "web", "production", `{}`, &tag); code != http.StatusOK || tag.BuildID != newBuild {
		t.Fatalf("tag the newest = %d %+v", code, tag)
	}
	for _, tc := range []struct{ name, tag, body, code string }{
		{"nope", "v1", `{}`, api.CodeSandboxTemplateNotFound},
		{"web", "-v1", `{}`, api.CodeValidation},
		{"web", oldBuild, `{}`, api.CodeValidation},
		{"web", "v1", `{"build_id":"v1.0.0"}`, api.CodeValidation},
		{"web", "v1", `{"build_id":"0b0e6a1c-2f6a-4c8e-9d43-0000000000ff"}`, api.CodeSandboxTemplateVersionNotFound},
		{"web", "v1", `{"build_id":"` + goneBuild + `"}`, api.CodeSandboxTemplateBuildUnavailable},
	} {
		var p api.Problem
		if f.tag(t, http.MethodPut, tc.name, tc.tag, tc.body, &p); p.Code != tc.code {
			t.Errorf("put %s %s %s = %q, want %q", tc.name, tc.tag, tc.body, p.Code, tc.code)
		}
	}
	var builds api.SandboxTemplateVersionList
	if code := f.named(t, f.h.ListTemplateBuilds, http.MethodGet, "web", "", &builds); code != http.StatusOK || len(builds.Items) != 3 ||
		!slices.Equal(builds.Items[0].Tags, []string{"production"}) || builds.Items[2].Available {
		t.Fatalf("builds = %d %+v", code, builds)
	}
	var tpl api.SandboxTemplate
	if f.named(t, f.h.GetTemplate, http.MethodGet, "web", "", &tpl); len(tpl.Tags) != 2 {
		t.Fatalf("template = %+v", tpl)
	}
	if code := f.tag(t, http.MethodDelete, "web", "v1.0.0", "", nil); code != http.StatusNoContent {
		t.Fatalf("delete = %d", code)
	}
	var p api.Problem
	if f.tag(t, http.MethodDelete, "web", "v1.0.0", "", &p); p.Code != api.CodeSandboxTemplateVersionNotFound {
		t.Fatalf("a second delete = %+v", p)
	}
}

func TestCreateFromATemplateVersion(t *testing.T) {
	f := builtTemplate(t)
	if code := f.tag(t, http.MethodPut, "web", "v1.0.0", `{"build_id":"`+oldBuild+`"}`, nil); code != http.StatusOK {
		t.Fatalf("tag = %d", code)
	}
	start := func(ref, key, cmd string, pinned bool) {
		t.Helper()
		sb, code := f.create(t, pro(), `{"template":"`+ref+`"}`)
		if code != http.StatusCreated || sb.Template != ref {
			t.Fatalf("create %s = %d %+v", ref, code, sb)
		}
		pin := f.store.admitted.TemplatePin
		if pin == nil || pin.RootfsKey != key || pin.StartCmd != cmd || pin.Version != pinned {
			t.Fatalf("create %s admitted %+v, want %s %q pinned=%v", ref, pin, key, cmd, pinned)
		}
	}
	const oldKey, newKey = "apps/sbt-x/old.ext4", "apps/sbt-x/new.ext4"
	start("web", newKey, "serve-now", false)
	start("web:default", newKey, "serve-now", false)
	start("web:v1.0.0", oldKey, "serve-then", true)
	start("web:"+newBuild, newKey, "", true)
	// Rolled back: the plain name starts the old build.
	if code := f.tag(t, http.MethodPut, "web", "default", `{"build_id":"`+oldBuild+`"}`, nil); code != http.StatusOK {
		t.Fatalf("tag default = %d", code)
	}
	start("web", oldKey, "serve-then", true)
	for ref, want := range map[string]string{
		"web:v2":           api.CodeSandboxTemplateVersionNotFound,
		"web:" + goneBuild: api.CodeSandboxTemplateBuildUnavailable,
		"web:":             api.CodeValidation,
		"web:a:b":          api.CodeValidation,
		"nope:v1":          api.CodeSandboxTemplateNotFound,
	} {
		var p api.Problem
		if f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"template":"`+ref+`"}`, "", &p); p.Code != want {
			t.Errorf("create %s = %q, want %q", ref, p.Code, want)
		}
	}
}
