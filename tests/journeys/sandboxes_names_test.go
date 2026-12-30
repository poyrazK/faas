package journeys

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Named sandboxes from the CLI (ADR-20261224200000 §1): a script asks for a
// session by name twice and gets the same one, extends it, and can use the
// name again once it closed the session.
func TestSandboxNames(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJourney{tg: tg, label: tg.slug("sbxnm")}
	s := newStory(t)
	s.check("a_name_finds_one_open_session_and_is_free_again", j.names)
}

func (j *sandboxJourney) names(t *testing.T) {
	name := j.tg.slug("named")
	create := func(extra ...string) (string, bool) {
		t.Helper()
		args := append([]string{"sandbox", "session", "create", "--preset", "codex", "--name", name, "--label", "e2ej=" + j.label, "--json"}, extra...)
		res := j.tg.run(t, 2*time.Minute, args...)
		if res.exit != 0 {
			if strings.Contains(res.problem(), "sandbox_unsupported") || strings.Contains(res.problem(), "capability_not_released") {
				t.Skipf("sandboxes are unavailable here: %s", j.tg.redact(res.problem()))
			}
			return "", false
		}
		var sb struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(res.stdout, &sb); err != nil || sb.ID == "" || sb.Name != name {
			t.Fatalf("create --name printed %s", j.tg.redact(tail(string(res.stdout), 400)))
		}
		return sb.ID, true
	}
	first, ok := create("--get-or-create")
	if !ok {
		t.Fatal("create --name --get-or-create failed")
	}
	closeSession := func(id string) {
		t.Helper()
		if res := j.tg.run(t, time.Minute, "sandbox", "session", "rm", id); res.exit != 0 {
			t.Errorf("close %s = exit %d, %s", id, res.exit, j.tg.redact(res.problem()))
		}
	}
	t.Cleanup(func() { closeSession(first) })
	if again, ok := create("--get-or-create"); !ok || again != first {
		t.Errorf("a second get-or-create gave %q, want the open session %q", again, first)
	}
	if other, ok := create(); ok {
		closeSession(other)
		t.Errorf("a plain create took a name in use and made %s", other)
	}
	j.tg.ok(t, time.Minute, "sandbox", "session", "update", first, "--lifetime", "30m")
	// Two sessions of one batch get numbered names, and a taken one starts none
	// (amendment 2).
	batch := j.tg.run(t, 2*time.Minute, "sandbox", "session", "create", "--preset", "codex", "--name", name, "--count", "2", "--label", "e2ej="+j.label, "--json")
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(batch.stdout)), "\n") {
		var sb struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}
		if json.Unmarshal([]byte(line), &sb) == nil && sb.ID != "" {
			names = append(names, sb.Name)
			t.Cleanup(func() { closeSession(sb.ID) })
		}
	}
	if batch.exit != 0 || len(names) != 2 || names[0] != name+"-1" || names[1] != name+"-2" {
		t.Errorf("a batch of 2 named %s = exit %d, names %v: %s", name, batch.exit, names, j.tg.redact(batch.problem()))
	} else if res := j.tg.run(t, 2*time.Minute, "sandbox", "session", "create", "--preset", "codex", "--name", name, "--count", "2", "--label", "e2ej="+j.label); res.exit == 0 ||
		!strings.Contains(res.problem(), name+"-1") {
		t.Errorf("a batch under taken names = exit %d, %s", res.exit, j.tg.redact(res.problem()))
	}
	closeSession(first)
	second, ok := create("--get-or-create")
	if !ok || strings.EqualFold(second, first) {
		t.Fatalf("after closing it, the name gave %q; want a new session", second)
	}
	closeSession(second)
}
