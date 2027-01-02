package api

import (
	"slices"
	"testing"
)

// adr: 20270101160500 — an action carries its own field and no other.
func TestSandboxSelfRequestValidate(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   SandboxSelfRequest
		ok   bool
	}{
		{"checkpoint", SandboxSelfRequest{Action: "checkpoint", Name: "before"}, true},
		{"checkpoint without a name", SandboxSelfRequest{Action: "checkpoint"}, false},
		{"extend", SandboxSelfRequest{Action: "extend", ExtendSeconds: 60}, true},
		{"extend by less than nothing", SandboxSelfRequest{Action: "extend", ExtendSeconds: -60}, false},
		{"ports", SandboxSelfRequest{Action: "ports", Port: 3000}, true},
		{"ports with a name", SandboxSelfRequest{Action: "ports", Port: 3000, Name: "x"}, false},
		{"unknown", SandboxSelfRequest{Action: "delete"}, false},
		{"empty", SandboxSelfRequest{}, false},
	} {
		if got := tc.in.Validate() == nil; got != tc.ok {
			t.Errorf("%s: accepted %v, want %v", tc.name, got, tc.ok)
		}
	}
}

func TestNormalizeSandboxSelfService(t *testing.T) {
	got, prob := NormalizeSandboxSelfService([]string{"ports", "checkpoint", "ports"})
	if prob != nil || !slices.Equal(got, []string{"checkpoint", "ports"}) {
		t.Errorf("got %v, %v", got, prob)
	}
	if got, prob := NormalizeSandboxSelfService(nil); prob != nil || got != nil {
		t.Errorf("nothing = %v, %v", got, prob)
	}
	if _, prob := NormalizeSandboxSelfService([]string{"all"}); prob == nil {
		t.Error("an unknown action was accepted")
	}
}
