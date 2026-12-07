package main

// adr: 20261202210153 — the starter library ships in gregalectl: library
// lists it without reaching apid and add --from-library writes a rule's exact
// library text.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgewaf"
)

func libraryRule(t *testing.T, id string) api.EdgeWAFEmergencyRule {
	t.Helper()
	r, found, err := edgewaf.EmergencyLibraryRule(id)
	if err != nil || !found {
		t.Fatalf("library rule %s: found=%v err=%v", id, found, err)
	}
	return r
}

func TestWAFEmergencyLibrary(t *testing.T) {
	set, err := edgewaf.EmergencyLibrary()
	if err != nil || len(set.Rules) == 0 {
		t.Fatalf("library: %d rules, %v", len(set.Rules), err)
	}
	// No session: library must not reach apid.
	t.Setenv("HOME", t.TempDir())
	out, stderr, restore := captureOperatorIO()
	defer restore()
	if code := cmdWAFEmergencyDispatch([]string{"library"}); code != 0 {
		t.Fatalf("library exit = %d, stderr=%s", code, stderr)
	}
	for _, r := range set.Rules {
		if !strings.Contains(out.String(), r.ID) || !strings.Contains(out.String(), r.Reference) {
			t.Errorf("library output lacks %s %s:\n%s", r.ID, r.Reference, out)
		}
	}

	out.Reset()
	gm4 := libraryRule(t, "GM-0004")
	if code := cmdWAFEmergencyDispatch([]string{"library", "--id", "GM-0004"}); code != 0 || !strings.Contains(out.String(), gm4.Rule) {
		t.Fatalf("library --id exit=%d out=%q stderr=%q", code, out, stderr)
	}
	stderr.Reset()
	if code := cmdWAFEmergencyDispatch([]string{"library", "--id", "GM-0999"}); code != 2 || !strings.Contains(stderr.String(), `no library rule "GM-0999"`) {
		t.Fatalf("library unknown id exit=%d stderr=%q", code, stderr)
	}

	out.Reset()
	jsonOutput = true
	if code := cmdWAFEmergencyDispatch([]string{"library"}); code != 0 {
		t.Fatalf("library --json exit = %d, stderr=%s", code, stderr)
	}
	got, err := api.ParseEdgeWAFEmergencyRuleSet(json.RawMessage(out.Bytes()))
	if err != nil || len(got.Rules) != len(set.Rules) {
		t.Fatalf("library --json = %q (%v)", out, err)
	}

	out.Reset()
	if code := cmdWAFEmergencyDispatch([]string{"library", "--id", "GM-0004"}); code != 0 {
		t.Fatalf("library --id --json exit = %d, stderr=%s", code, stderr)
	}
	var one api.EdgeWAFEmergencyRule
	if err := json.Unmarshal(out.Bytes(), &one); err != nil || one != gm4 {
		t.Fatalf("library --id --json = %q (%v), want %+v", out, err, gm4)
	}
}
