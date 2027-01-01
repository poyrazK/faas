package sandboxes_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// gregale_sandbox boots the image or template its open names (ADR-20261207200000
// §1), for a thread's call and for a run's, and refuses one it cannot boot
// rather than opening the standard sandbox.
func TestExecSessionBootsItsSource(t *testing.T) {
	const jobID = "11111111-1111-1111-1111-111111111111"
	templates := map[string]agentstore.SandboxTemplate{
		"ready":    {ID: "template-id", LiveDeploymentID: "build-v1", LiveRootfsKey: "rootfs"},
		"building": {ID: "template-new"},
	}
	for name, tc := range map[string]struct {
		open                    agentstore.ExecOpen
		imageOff                bool
		flagOff                 bool
		code                    string
		preset, ref, job, templ string
		ensured                 int
	}{
		"image": {open: agentstore.ExecOpen{Image: "alpine:3"}, preset: api.SandboxPresetImage,
			ref: "docker.io/library/alpine:3", job: jobID, ensured: 1},
		"image, image runs off": {open: agentstore.ExecOpen{Image: "alpine:3"}, imageOff: true, code: api.CodeSandboxUnsupported},
		"template": {open: agentstore.ExecOpen{Template: "ready"}, preset: api.SandboxPresetTemplate,
			ref: api.SandboxTemplateRefPrefix + "ready", templ: "template-id"},
		"template, no build":   {open: agentstore.ExecOpen{Template: "building"}, code: api.ErrSandboxTemplateNotReady("building").Code},
		"template, unknown":    {open: agentstore.ExecOpen{Template: "gone"}, code: api.ErrSandboxTemplateNotFound("gone").Code},
		"preset":               {open: agentstore.ExecOpen{Preset: "codex"}, preset: "codex"},
		"refused shape, image": {open: agentstore.ExecOpen{Image: "alpine:3", RAMMB: 1}, code: api.CodeValidation},
		"code interpreter": {open: agentstore.ExecOpen{Preset: "code-interpreter"}, preset: api.SandboxPresetImage,
			ref: "docker.io/library/code:1", job: jobID, ensured: 1},
		"code interpreter, flag off": {open: agentstore.ExecOpen{Preset: "code-interpreter"}, flagOff: true, code: api.CodeSandboxUnsupported},
	} {
		for _, run := range []bool{false, true} {
			t.Run(name+map[bool]string{false: ", thread", true: ", run"}[run], func(t *testing.T) {
				f := newFixture(t)
				f.store.templates = templates
				f.h.CodeInterpreterImage = "code:1"
				f.h.CapabilityOn = func(_ *http.Request, _ state.Account, _ string) bool { return !tc.flagOff }
				ensured := 0
				if !tc.imageOff {
					f.h.EnsureImage = func(_ context.Context, _ state.Account, src api.SandboxImageSource) (string, string, *api.Problem) {
						ensured++
						if src.PublicOnly != (tc.open.Image != "") {
							t.Errorf("image %s: public only = %v", src.Image, src.PublicOnly)
						}
						return jobID, "docker.io/library/" + src.Image, nil
					}
				}
				var p *api.Problem
				if run {
					_, _, p = f.h.AdmitRunExecSession(t.Context(), pro(), tc.open, runCall("run-1", "call-1"))
				} else {
					_, _, p = f.h.AdmitExecSession(t.Context(), pro(), tc.open,
						agentstore.SandboxTaskCall{EndpointID: "ep-1", ThreadID: "t-1", ToolCallID: "call_1", IssuedAt: f.now})
				}
				if ensured != tc.ensured {
					t.Errorf("%d images ensured, want %d", ensured, tc.ensured)
				}
				if tc.code != "" {
					if p == nil || p.Code != tc.code || len(f.store.sessions) != 0 {
						t.Fatalf("problem = %+v, %d sessions; want %s and none", p, len(f.store.sessions), tc.code)
					}
					return
				}
				a := f.store.admitted
				if p != nil || len(f.store.sessions) != 1 || a.Preset != tc.preset || a.ImageRef != tc.ref || a.ImageJobID != tc.job || a.TemplateID != tc.templ {
					t.Fatalf("problem = %+v, admitted preset %q ref %q job %q template %q", p, a.Preset, a.ImageRef, a.ImageJobID, a.TemplateID)
				}
			})
		}
	}
}

// A run that holds all the sessions it may is refused before its image is
// cached, which may evict another.
func TestFullRunCachesNoImage(t *testing.T) {
	f := newFixture(t)
	f.h.EnsureImage = func(context.Context, state.Account, api.SandboxImageSource) (string, string, *api.Problem) {
		t.Error("an image was cached for a refused open")
		return "", "", nil
	}
	f.store.runs.err = agentstore.ErrRunToolSessionsFull
	if _, _, p := f.h.AdmitRunExecSession(t.Context(), pro(), agentstore.ExecOpen{Image: "alpine:3"}, runCall("run-1", "call-1")); p == nil ||
		p.Code != api.CodeAgentLimit {
		t.Fatalf("problem = %+v", p)
	}
}
