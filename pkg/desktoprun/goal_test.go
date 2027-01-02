package desktoprun

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261215080439 amendment 12
func TestSplitGoal(t *testing.T) {
	yes, no := true, false
	long := strings.Repeat("é", api.SandboxDesktopRunGoalProblemMaxChars+50)
	for name, tc := range map[string]struct {
		in, text string
		reached  *bool
		problem  string
	}{
		"reached":               {"GOAL: reached\nExported 42 rows.", "Exported 42 rows.", &yes, ""},
		"not reached":           {"GOAL: not reached - the site asks for a login.\n\nI opened the page.", "I opened the page.", &no, "the site asks for a login."},
		"markup":                {"**GOAL: not reached** — out of stock\nDone.", "Done.", &no, "out of stock"},
		"markup on the name":    {"**Goal:** reached\nDone.", "Done.", &yes, ""},
		"an en dash":            {"GOAL: not reached – no access", "", &no, "no access"},
		"no reason":             {"GOAL: not reached\nI gave up.", "I gave up.", &no, ""},
		"a sentence before":     {"Here is the result.\n\nGOAL: reached\nIt costs $6.", "Here is the result.\nIt costs $6.", &yes, ""},
		"the answer on it":      {"GOAL: reached. It costs $6.", "It costs $6.", &yes, ""},
		"JSON after it":         {"GOAL: reached\n{\"rows\": 42}", "{\"rows\": 42}", &yes, ""},
		"a negative number":     {"GOAL: reached -12", "-12", &yes, ""},
		"a dash and a negative": {"GOAL: reached - -12", "-12", &yes, ""},
		"a quoted answer":       {`GOAL: reached "abc"`, `"abc"`, &yes, ""},
		"markup in the answer":  {"**GOAL: reached** **6**", "**6**", &yes, ""},
		"markup over it all":    {"**GOAL: reached. It costs $6.**", "It costs $6.", &yes, ""},
		"bold with a stop":      {"**GOAL: reached.**\nDone.", "Done.", &yes, ""},
		"underscores":           {"_GOAL: reached_\nDone.", "Done.", &yes, ""},
		"markup on not":         {"GOAL: **not** reached - no access\nx", "x", &no, "no access"},
		"a hyphen":              {"GOAL: not-reached: no access\nx", "x", &no, "no access"},
		"two spaces":            {"GOAL: not  reached - no access\nx", "x", &no, "no access"},
		"in part":               {"GOAL: partially reached - 2 of 3 saved\nx", "x", &no, "2 of 3 saved"},
		"not fully":             {"GOAL: not fully reached - 2 of 3 saved\nx", "x", &no, "2 of 3 saved"},
		"a list marker":         {"- GOAL: not reached - no access\nx", "x", &no, "no access"},
		"only the line":         {"GOAL: reached", "", &yes, ""},
		"windows line ends":     {"GOAL: not reached - no access\r\nI tried.", "I tried.", &no, "no access"},
		"a long reason":         {"GOAL: not reached - " + long + "\nx", "x", &no, strings.Repeat("é", api.SandboxDesktopRunGoalProblemMaxChars)},
		"no line":               {"Exported 42 rows.", "Exported 42 rows.", nil, ""},
		"too late in the text":  {"a\nb\nc\nGOAL: reached", "a\nb\nc\nGOAL: reached", nil, ""},
		"another word":          {"GOAL: reachedness\nx", "GOAL: reachedness\nx", nil, ""},
		"the goal in a phrase":  {"The goal: reached by bus", "The goal: reached by bus", nil, ""},
		"a JSON answer with it": {`{"note":"GOAL: reached"}`, `{"note":"GOAL: reached"}`, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			text, v := SplitGoal(tc.in)
			if text != tc.text || v.Problem != tc.problem || (v.Reached == nil) != (tc.reached == nil) || v.Reached != nil && *v.Reached != *tc.reached {
				t.Errorf("SplitGoal = %q, %+v", text, v)
			}
		})
	}
	for _, line := range []string{"GOAL: reached", "GOAL: not reached", "GOAL: not reached -"} {
		if text, v := SplitGoal(line); text != "" || v.Reached == nil || v.Answer() == "" {
			t.Errorf("%q alone = %q, %+v, answer %q", line, text, v, v.Answer())
		}
	}
}

// adr: 20261215080439 amendment 12 — each provider is asked for the line, also
// when it answers again.
func TestRequestsAskForTheGoalLine(t *testing.T) {
	for name, build := range map[string]func(Input) ([]byte, error){"anthropic": Request, "openai": OpenAIRequest} {
		for _, schema := range []json.RawMessage{nil, json.RawMessage(`{"type":"object"}`)} {
			in := Input{Goal: "Export", Model: "m", Schema: schema}
			body, err := build(in)
			if err != nil || strings.Count(string(body), "GOAL: not reached - ") != 1 {
				t.Errorf("%s, schema %s: %v %s", name, schema, err, body)
			}
			in.Retry = &Retry{Content: json.RawMessage(`[]`), Problem: "no rows"}
			if body, err = build(in); err != nil || !strings.Contains(string(body), "with the GOAL line and then only the JSON value") {
				t.Errorf("%s retry, schema %s: %v %s", name, schema, err, body)
			}
		}
	}
}
