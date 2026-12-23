package journeys

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSandboxFreePlan is a Free customer using sandboxes (ADR-20261222150000):
// a plain ephemeral session starts, runs a command and closes; each feature
// that starts on Hobby is refused by the limit it names; and a sandbox job is
// refused, because every job starts from a stored source and Free stores none.
// It runs only on a Free account (the free-plan-journeys workflow's fixture)
// and skips on any other plan.
func TestSandboxFreePlan(t *testing.T) {
	tg := needs(t, tierFull, true)
	if plan := str(object(t, tg.ok(t, time.Minute, "whoami").stdout), "plan"); plan != "free" {
		t.Skipf("the account is on %s; this journey needs a Free account", plan)
	}
	t.Parallel()
	j := &sandboxJourney{tg: tg, key: tg.token, label: tg.slug("sbxfree"), top: t}
	s := newStory(t)
	if !s.step("plain_session", j.freePlainSession) {
		return
	}
	if j.id == "" {
		t.Skip("sandbox sessions are not offered here")
	}
	s.check("paid_features_refused", j.freeFeaturesRefused)
	s.check("jobs_refused", j.freeJobsRefused)
}

func (j *sandboxJourney) freePlainSession(t *testing.T) {
	// Free holds three API keys, so use the run's own where it has one. A run
	// on the CLI's saved login has none to send to the API.
	if j.key == "" {
		j.key, _ = j.tg.scopedKeyWithID(t, j.cleanupOwner(t), "sandbox", "deploy:write", "sandboxes:write")
	}
	j.id = j.createSessionOwned(t, t, map[string]any{})
	j.token = j.waitReady(t, j.id)
	if out := j.mustRun(t, "", "echo free-ok"); out != "free-ok" {
		t.Errorf("command printed %q, want free-ok", out)
	}
	j.close(t)
}

// freeFeaturesRefused asks for one paid feature at a time. The refusal comes
// before admission, so there is no session to close; one that starts anyway
// is closed here and fails the step.
func (j *sandboxJourney) freeFeaturesRefused(t *testing.T) {
	for _, tc := range []struct {
		limit string
		body  map[string]any
	}{
		{"SandboxPersistentMax", map[string]any{"kind": "persistent"}},
		{"SandboxBrowserActionsMax", map[string]any{"browser": true}},
		{"SandboxDockerEnabled", map[string]any{"docker": true}},
		{"SandboxWebDistinctDomains", map[string]any{"network": map[string]any{"mode": "web"}}},
		{"SandboxTemplatesMax", map[string]any{"template": j.label}},
	} {
		body := map[string]any{"preset": "codex", "labels": map[string]string{"e2ej": j.label}}
		for k, v := range tc.body {
			body[k] = v
		}
		res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", body, j.key)
		if res.err == nil && res.status < http.StatusMultipleChoices {
			if id := str(object(t, res.body), "id"); id != "" {
				j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
			}
		}
		if res.err != nil || res.status != http.StatusForbidden || problemCode(res.body) != "agent_limit" ||
			!strings.Contains(string(res.body), tc.limit) || !strings.Contains(string(res.body), "/docs/plans") {
			t.Errorf("create asking for %v on Free: want 403 agent_limit naming %s with a plans link, got %s",
				tc.body, tc.limit, j.tg.redact(res.String()))
		}
	}
}

// freeJobsRefused submits a job from a local directory and one from a
// repository, the two sources a customer starts with.
func (j *sandboxJourney) freeJobsRefused(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte("free sandbox job\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, source := range [][]string{{"--source", src}, {"--repo", "gregale-dev/" + j.label}} {
		args := append([]string{"sandbox", "job", "run", "--json"}, source...)
		res := j.tg.run(t, sandboxJobWait, append(args, "--", "true")...)
		if res.exit == 0 || jobProblemCode(res) != "sandbox_unsupported" || !strings.Contains(string(res.stderr), "/docs/plans") {
			t.Errorf("sandbox job with %s on Free: want sandbox_unsupported with a plans link, got exit %d: %s%s",
				source[0], res.exit, tail(string(res.stdout), 300), j.tg.redact(tail(string(res.stderr), 600)))
		}
	}
}
