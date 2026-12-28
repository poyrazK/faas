// adr: 20261223090000
package issues

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const explanationTestInput = `{"id":"i","first_release":{"deployment_id":"d1"},"previous_release":{"deployment_id":"d0"},"latest_occurrence":{"deployment_id":"d2"}}`

func TestParseExplanationBoundsAndRedacts(t *testing.T) {
	// Joined here so secret scanners do not take the fixture for a real key.
	key := "sk_" + "live_" + "abcdefghijklmnopqrstuvwx"
	raw := `{"summary":" Checkout fails\u001b[31m when the cart is empty ","cause":"cart.items[0] with token=` + key + `",
		"location":{"file":"src/cart.js","line":-4},"suspect_deployment_id":"d1","confidence":"High",
		"evidence":[{"source":"code","reference":"src/cart.js:12","detail":"no length check"},{"source":"made-up","reference":"","detail":""}],
		"next_steps":["` + strings.Repeat("x", 5000) + `",""],"extra":true}`
	got, err := ParseExplanation(json.RawMessage(raw), json.RawMessage(explanationTestInput))
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(got.Summary, 0x1b) || got.Confidence != "high" || got.SuspectDeploymentID != "d1" || got.Location.Line != 0 {
		t.Fatalf("answer = %+v", got)
	}
	if strings.Contains(got.Cause, key) {
		t.Fatalf("cause keeps a secret: %q", got.Cause)
	}
	if len(got.Evidence) != 1 || got.Evidence[0].Source != "code" || len(got.NextSteps) != 1 || len(got.NextSteps[0]) > explanationShortBytes+32 {
		t.Fatalf("evidence %+v, next steps %d", got.Evidence, len(got.NextSteps))
	}
}

func TestParseExplanationRedactsAKeySplitByInvisibleCharacters(t *testing.T) {
	head, tail := "sk_"+"live_"+"abcdefgh", "ijklmnopqrstuvwx"
	for name, sep := range map[string]string{"zero width space": "\u200b", "control": "\x01", "soft hyphen": "\u00ad"} {
		raw, err := json.Marshal(map[string]any{"summary": "s", "cause": "key " + head + sep + tail, "confidence": "low",
			"evidence": []any{map[string]any{"detail": head + sep + tail}}})
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseExplanation(raw, nil)
		if err != nil || strings.Contains(got.Cause+got.Evidence[0].Detail, tail) {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}

func TestParseExplanationKeepsAnAnswerWithOddTypes(t *testing.T) {
	raw := `{"summary":"s","cause":"c","confidence":"low","evidence":["seen in the log",{"reference":7,"detail":"x"},3],
		"location":{"file":"a.go","line":"42"},"suspect_deployment_id":5,"next_steps":"Add a nil check","unknowns":[{"a":1},"why"]}`
	got, err := ParseExplanation(json.RawMessage(raw), json.RawMessage(explanationTestInput))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Evidence) != 2 || got.Evidence[0].Detail != "seen in the log" || got.Location == nil || got.Location.Line != 42 ||
		got.SuspectDeploymentID != "" || len(got.NextSteps) != 1 || got.NextSteps[0] != "Add a nil check" || len(got.Unknowns) != 1 {
		t.Fatalf("answer = %+v", got)
	}
}

func TestParseExplanationDropsReleaseItWasNotGiven(t *testing.T) {
	for id, want := range map[string]string{"d0": "d0", "d2": "d2", "d9": ""} {
		raw := `{"summary":"s","cause":"c","confidence":"low","evidence":[{"detail":"x"}],"suspect_deployment_id":"` + id + `"}`
		got, err := ParseExplanation(json.RawMessage(raw), json.RawMessage(explanationTestInput))
		if err != nil || got.SuspectDeploymentID != want {
			t.Errorf("%s: %q %v, want %q", id, got.SuspectDeploymentID, err, want)
		}
	}
}

func TestParseExplanationRefusesUnusableAnswers(t *testing.T) {
	for name, raw := range map[string]string{
		"empty":          "",
		"not an object":  `["x"]`,
		"no cause":       `{"summary":"s","confidence":"low","evidence":[{"detail":"x"}]}`,
		"no evidence":    `{"summary":"s","cause":"c","confidence":"low"}`,
		"odd confidence": `{"summary":"s","cause":"c","confidence":"certain","evidence":[{"detail":"x"}]}`,
	} {
		if _, err := ParseExplanation(json.RawMessage(raw), nil); !errors.Is(err, ErrExplanationUnusable) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
