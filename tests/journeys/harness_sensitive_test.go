package journeys

import (
	"encoding/json"
	"strings"
	"testing"
)

// A login with characters JSON escapes is found and redacted in an answer.
func TestHarnessSensitiveValueInJSON(t *testing.T) {
	const value = "E2e-pw-&<9"
	raw, err := json.Marshal(map[string]any{"steps": json.RawMessage(`[{"text":"` + value + `"}]`)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), value) {
		t.Fatalf("the answer holds the value as it is, so this checks nothing: %s", raw)
	}
	if !carriesAny(raw, "other", value) || carriesAny(raw, "other") {
		t.Errorf("carriesAny misjudges %s", raw)
	}
	tg := &target{}
	tg.addSensitive(value)
	if got := tg.redact(string(raw) + value); strings.Count(got, "<credential>") != 2 {
		t.Errorf("redacted to %s", got)
	}
}
