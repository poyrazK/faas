package sandboxes_test

// adr: 20261227171500 — who may set a paused retention, and its range.

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestPausedRetention(t *testing.T) {
	const maxSec = 100 * 365 * 86_400
	for _, tc := range []struct {
		name, kind string
		seconds    int64
		off        bool
		create     int
		update     int
		code       string
	}{
		{name: "an hour", kind: "persistent", seconds: 3600, create: http.StatusCreated, update: http.StatusOK},
		{name: "100 years", kind: "persistent", seconds: maxSec, create: http.StatusCreated, update: http.StatusOK},
		{name: "the plan's", kind: "persistent", seconds: 0, create: http.StatusCreated, update: http.StatusOK},
		{name: "too short", kind: "persistent", seconds: 3599, create: http.StatusBadRequest, update: http.StatusBadRequest, code: api.CodeValidation},
		{name: "too long", kind: "persistent", seconds: maxSec + 1, create: http.StatusBadRequest, update: http.StatusBadRequest, code: api.CodeValidation},
		{name: "negative", kind: "persistent", seconds: -1, create: http.StatusBadRequest, update: http.StatusBadRequest, code: api.CodeValidation},
		{name: "ephemeral", kind: "ephemeral", seconds: 3600, create: http.StatusBadRequest, update: http.StatusBadRequest, code: api.CodeValidation},
		{name: "off", kind: "persistent", seconds: 3600, off: true, create: http.StatusUnprocessableEntity, update: http.StatusUnprocessableEntity, code: api.CodeSandboxUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.h.Persistent, f.h.PausedRetention = true, !tc.off
			var got struct {
				api.Sandbox
				Code string `json:"code"`
			}
			body := fmt.Sprintf(`{"preset":"codex","kind":%q,"paused_retention_s":%d}`, tc.kind, tc.seconds)
			if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &got); code != tc.create || got.Code != tc.code {
				t.Fatalf("create = %d %+v", code, got)
			}
			if tc.create == http.StatusCreated && got.PausedRetentionS != tc.seconds {
				t.Fatalf("created with %d, want %d", got.PausedRetentionS, tc.seconds)
			}
			sb, _ := f.create(t, pro(), fmt.Sprintf(`{"preset":"codex","kind":%q}`, tc.kind))
			got.Code, got.PausedRetentionS = "", 0
			if code := f.call(t, f.h.Update, pro(), http.MethodPatch, "", fmt.Sprintf(`{"paused_retention_s":%d}`, tc.seconds), sb.ID, &got); code != tc.update || got.Code != tc.code {
				t.Fatalf("update = %d %+v", code, got)
			}
			if tc.update == http.StatusOK && got.PausedRetentionS != tc.seconds {
				t.Fatalf("updated to %d, want %d", got.PausedRetentionS, tc.seconds)
			}
		})
	}
}

// A paused session goes back to the caller's own plan, and an account whose
// plan has no persistent sessions cannot buy itself time.
func TestPausedRetentionPlan(t *testing.T) {
	f := newFixture(t)
	f.h.Persistent, f.h.PausedRetention = true, true
	sb, _ := f.create(t, pro(), `{"preset":"codex","kind":"persistent","paused_retention_s":7200}`)
	for i := range f.store.sessions {
		if f.store.sessions[i].ID == sb.ID {
			f.store.sessions[i].State = agentstore.SandboxPaused
		}
	}
	var got api.Sandbox
	if code := f.call(t, f.h.Update, pro(), http.MethodPatch, "", `{"paused_retention_s":0}`, sb.ID, &got); code != http.StatusOK || got.PausedRetentionS != 0 {
		t.Fatalf("back to the plan's = %d %+v", code, got)
	}
	want := time.Duration(api.SandboxPausedRetentionDays[api.PlanPro.PlanIndex()]) * 24 * time.Hour
	if f.store.planRetention != want {
		t.Fatalf("the plan's retention = %s, want %s", f.store.planRetention, want)
	}
	free := pro()
	free.Plan = api.PlanFree
	var p api.Problem
	if code := f.call(t, f.h.Update, free, http.MethodPatch, "", `{"paused_retention_s":7200}`, sb.ID, &p); code != http.StatusForbidden || p.Code != api.CodeAgentLimit {
		t.Fatalf("a downgraded account's change = %d %+v", code, p)
	}
}
