package fcvm

import (
	"context"
	"math/rand/v2"
	"strings"
	"testing"
)

// adr: 20261226200000 §6 — a value is masked wherever the guest's writes split
// it, and other text passes unchanged.
func TestAgentSecretMaskAcrossChunks(t *testing.T) {
	m := newAgentSecretMask(map[string]string{"A": "aaab-secret", "B": "aaab-secret-longer", "C": "line one\nline two"})
	const text = "aaaaab-secret x aaab-secret-longer aaab-secret-lo aaab-secre line one\nline two line one\\nline two aaa"
	const want = "aa*** x *** ***-lo aaab-secre *** *** aaa"
	for seed := range uint64(500) {
		r := rand.New(rand.NewPCG(seed, 1))
		var got strings.Builder
		receive, flush := m.receiver(func(_ context.Context, _ string, chunk []byte) error { got.Write(chunk); return nil })
		for rest := text; rest != ""; {
			n := 1 + r.IntN(min(len(rest), 9))
			if err := receive(t.Context(), agentStdout, []byte(rest[:n])); err != nil {
				t.Fatal(err)
			}
			rest = rest[n:]
		}
		if err := flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got.String() != want {
			t.Fatalf("seed %d: %q, want %q", seed, got.String(), want)
		}
	}
	if got := string(m.bytes([]byte(text), false)); got != want {
		t.Fatalf("at once: %q", got)
	}
	none := newAgentSecretMask(nil)
	if got := string(none.bytes([]byte(text), true)); got != text {
		t.Fatalf("without secrets: %q", got)
	}
}

// What the run says may hold a value anywhere JSON has text, and stays JSON.
func TestAgentSecretMaskKeepsJSON(t *testing.T) {
	m := newAgentSecretMask(map[string]string{"A": "12345678", "B": "1,2,3,4,5"})
	for in, want := range map[string]string{
		`{"a":[1,2,3,4,5]}`:            `{"a":[1,2,3,4,5]}`,
		`{"a":12345678}`:               `{"a":"***"}`,
		`{"a":[{"12345678":"<b>"}]}`:   `{"a":[{"***":"<b>"}]}`,
		`{"a":"\u0031,2,3,4,5","b":1}`: `{"a":"***","b":1}`,
	} {
		if got := string(m.json([]byte(in))); got != want {
			t.Errorf("%s = %s, want %s", in, got, want)
		}
	}
}
