// adr: 20261226090000 — a succeeded browser run saved as steps, its inputs,
// and the turns a repeat writes until a step no longer fits the page.
package desktoprun

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// shopPage is a page as BrowserPage writes it; controls are role|name.
func shopPage(address string, controls ...string) string {
	elements := []map[string]any{}
	for i, c := range controls {
		role, name, _ := strings.Cut(c, "|")
		elements = append(elements, map[string]any{"ref": i + 1, "role": role, "name": name})
	}
	raw, _ := json.Marshal(map[string]any{"url": address, "title": "Shop", "elements": elements,
		"text": "Controls:\n  {\"ref\":99,\"role\":\"button\",\"name\":\"Order\"}"})
	return BrowserPage(raw)
}

func ran(id, tool string, input map[string]any, result string, failed bool) Step {
	raw, _ := json.Marshal(input)
	content, _ := TurnContent(api.OutboundAIProviderAnthropic, ToolUse{ID: id, Name: tool, Input: raw})
	return Step{Content: content, Results: []Result{{ToolUseID: id, IsError: failed, Text: result}}}
}

const shop = "https://shop.test/"

func savedRun() []Step {
	home := shopPage(shop, "searchbox|Search", "button|Go", "link|Details", "link|Details")
	found := shopPage(shop+"?q=blue+mug", "searchbox|Search", "link|Order blue mug")
	return []Step{
		ran("t1", "navigate", map[string]any{"url": shop}, home, false),
		ran("t2", "snapshot", map[string]any{"max_chars": 0}, home, false),
		ran("t3", "type", map[string]any{"ref": 9, "text": "x", "submit": false}, "ref 9 is not on the page", true),
		ran("t4", "type", map[string]any{"ref": 1, "text": "blue mug", "submit": true}, found, false),
		ran("t5", ToolRequestHelp, map[string]any{"reason": "confirmation"}, "The person handed the browser back.\n\n"+found, false),
		ran("t6", "click", map[string]any{"ref": 2, "dialog": "accept", "dialog_text": ""}, shopPage(shop+"thanks"), false),
	}
}

func TestNewRecipeKeepsWhatWorked(t *testing.T) {
	steps, err := NewRecipe(savedRun())
	if err != nil {
		t.Fatal(err)
	}
	var tools []string
	for _, st := range steps {
		tools = append(tools, st.Tool)
		if st.Input["ref"] != nil {
			t.Errorf("%s keeps a ref: %v", st.Tool, st.Input)
		}
	}
	if got := strings.Join(tools, " "); got != "navigate type request_help click" {
		t.Fatalf("steps = %s", got)
	}
	if want := (RecipeTarget{Host: "shop.test", Role: "link", Name: "Order blue mug", N: 1, Count: 1}); *steps[3].Target != want {
		t.Errorf("click's target = %+v, want %+v", *steps[3].Target, want)
	}
	second, err := NewRecipe([]Step{savedRun()[0], ran("t2", "click", map[string]any{"ref": 4, "dialog": "none", "dialog_text": ""}, shopPage(shop), false)})
	if err != nil || second[1].Target.N != 2 || second[1].Target.Count != 2 {
		t.Errorf("the second of two like controls = %+v, %v", second[1].Target, err)
	}
}

func TestRecipeSignsIn(t *testing.T) {
	form := shopPage(shop+"login", "textbox|Email", "textbox|Password", "button|Sign in")
	steps, err := NewRecipe([]Step{
		ran("t1", "navigate", map[string]any{"url": shop + "login"}, form, false),
		ran("t2", ToolTypeSecret, map[string]any{"ref": 2, "name": "shop", "submit": true}, shopPage(shop+"account", "link|Orders"), false),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := RecipeCredentials(steps); !slices.Equal(got, []string{"shop"}) {
		t.Errorf("credentials = %v", got)
	}
	u, stop := NextReplay(steps, []Step{ran("recipe_1_run", "navigate", nil, shopPage(shop+"login", "link|Help", "textbox|Email", "textbox|Password"), false)})
	if stop != nil {
		t.Fatalf("stopped: %+v", stop)
	}
	if c, refusal := BrowserAction(u.Name, u.Input); refusal != "" || c.Kind != api.SandboxBrowserActionTypeSecret || c.Ref != 3 || c.Text != "shop" || !c.Submit {
		t.Errorf("repeat types %+v, %q", c, refusal)
	}
}

func TestNewRecipeRefusesWhatItCannotRepeat(t *testing.T) {
	point := Step{Content: json.RawMessage(`[{"type":"tool_use","id":"t1","name":"left_click","toolset_name":"computer","input":{"coordinate":[1,2]}}]`),
		Results: []Result{{ToolUseID: "t1", Toolset: "computer", Text: "OK"}}}
	for name, steps := range map[string][]Step{
		"a point on a screenshot": {point},
		"a drag between points":   {savedRun()[0], ran("t2", ToolDrag, map[string]any{"x": 1, "y": 2, "to_x": 3, "to_y": 4}, shopPage(shop), false)},
		"a run that only read":    savedRun()[1:2],
		"a control not listed":    {savedRun()[0], ran("t2", "hover", map[string]any{"ref": 50}, shopPage(shop), false)},
	} {
		if got, err := NewRecipe(steps); err == nil {
			t.Errorf("%s = %+v, want an error", name, got)
		}
	}
}

func TestRecipeInputs(t *testing.T) {
	steps, err := NewRecipe(append(savedRun(),
		ran("t7", "navigate", map[string]any{"url": shop + "items/blue%20mug?q=blue+mug&bluemug=1#blue%20mug"}, shopPage(shop), false)))
	if err != nil {
		t.Fatal(err)
	}
	r := Recipe{Goal: "Order a blue mug, not blue mugs", StartURL: shop, Steps: steps}
	values := map[string]string{"product": "blue mug"}
	saved, unused := r.Abstract(values)
	if unused != "" || saved.Goal != "Order a {{product}}, not blue mugs" || saved.Steps[1].Input["text"] != "{{product}}" ||
		saved.Steps[3].Target.Name != "Order {{product}}" ||
		saved.Steps[4].Input["url"] != shop+"items/{{product:path}}?q={{product:query}}&bluemug=1#{{product:query}}" {
		t.Fatalf("saved = %+v, unused %q", saved, unused)
	}
	got := saved.Render(map[string]string{"product": "50% {{product}}\n& red"})
	if got.Steps[1].Input["text"] != "50% {{product}}\n& red" || got.Steps[3].Target.Name != "Order 50% {{product}} & red" ||
		got.Steps[4].Input["url"] != shop+"items/50%25%20%7B%7Bproduct%7D%7D%0A&%20red?q=50%25+%7B%7Bproduct%7D%7D%0A%26+red&bluemug=1#50%25+%7B%7Bproduct%7D%7D%0A%26+red" {
		t.Errorf("rendered = %+v", got)
	}
	if saved.Steps[1].Input["text"] != "{{product}}" || r.Steps[1].Input["text"] != "blue mug" {
		t.Error("filling a recipe changed the recipe")
	}
	if _, unused := r.Abstract(map[string]string{"product": "blue mug", "size": "large"}); unused != "size" {
		t.Errorf("an input no step has = %q", unused)
	}
	whole, _ := Recipe{StartURL: shop + "a?b=1"}.Abstract(map[string]string{"page": shop + "a?b=1"})
	if whole.StartURL != "{{page}}" || whole.Render(map[string]string{"page": "https://x.test/?a=b"}).StartURL != "https://x.test/?a=b" {
		t.Errorf("a whole URL as an input = %q", whole.StartURL)
	}
}

// replay plays the recipe over pages, one answer for each turn, as
// outboundd and agentd do between them.
func replay(t *testing.T, recipe []RecipeStep, answers ...string) (turns []string, stop *ReplayStop, history []Step) {
	t.Helper()
	for {
		use, end := NextReplay(recipe, history)
		if end != nil {
			return turns, end, history
		}
		turns = append(turns, use.Name+string(use.Input))
		if len(turns) > len(answers) {
			t.Fatalf("turns = %v, more than the answers", turns)
		}
		answer := answers[len(turns)-1]
		content, err := TurnContent(api.OutboundAIProviderAnthropic, *use)
		if err != nil {
			t.Fatal(err)
		}
		history = append(history, Step{Content: content, Results: []Result{{ToolUseID: use.ID, Text: strings.TrimPrefix(answer, "!"),
			IsError: strings.HasPrefix(answer, "!")}}})
	}
}

func TestReplayRunsEveryStep(t *testing.T) {
	recipe, err := NewRecipe(savedRun())
	if err != nil {
		t.Fatal(err)
	}
	// The search box is another ref now, and the results load late.
	home := shopPage(shop, "link|Sale", "searchbox|Search", "button|Go")
	found := shopPage(shop, "searchbox|Search", "link|Order blue mug")
	turns, stop, _ := replay(t, recipe, home, found, "The person handed the browser back.\n\n"+found, shopPage(shop+"thanks"))
	if !stop.Done || len(turns) != 4 || turns[1] != `type{"ref":2,"submit":true,"text":"blue mug"}` {
		t.Fatalf("stop = %+v after %v", stop, turns)
	}
}

func TestReplayWaitsForASlowPage(t *testing.T) {
	recipe, _ := NewRecipe(savedRun())
	home, found := shopPage(shop, "searchbox|Search"), shopPage(shop, "link|Order blue mug")
	recipe = append(recipe[:2:2], recipe[3])
	turns, stop, _ := replay(t, recipe, home, home, home, found, shopPage(shop))
	want := []string{`navigate{"url":"https://shop.test/"}`, `type{"ref":1,"submit":true,"text":"blue mug"}`, `wait{"seconds":2}`,
		`wait{"seconds":5}`, `click{"dialog":"accept","dialog_text":"","ref":1}`}
	if !stop.Done || fmt.Sprint(turns) != fmt.Sprint(want) {
		t.Fatalf("turns = %v, stop %+v", turns, stop)
	}
}

func TestReplayStops(t *testing.T) {
	recipe, _ := NewRecipe(savedRun())
	home, found := shopPage(shop, "searchbox|Search"), shopPage(shop, "link|Order blue mug")
	twice := shopPage(shop, "link|Order blue mug", "link|Order blue mug")
	elsewhere := shopPage("https://other.test/", "searchbox|Search")
	raw := func(extra string) string {
		return BrowserPage([]byte(`{"url":"https://shop.test/","title":"Shop","elements":[{"ref":1,"role":"searchbox","name":"Search"}],"text":"","dialogs":[]` + extra + `}`))
	}
	signIn := []RecipeStep{recipe[0], {Tool: ToolRequestHelp, Input: map[string]any{"reason": "sign_in"}}}
	waitFor := []RecipeStep{recipe[0], {Tool: "wait_for_text", Input: map[string]any{"text": "Ready"}}}
	for name, tc := range map[string]struct {
		recipe  []RecipeStep
		answers []string
		step    int
		reason  string
	}{
		"a control is gone":       {recipe, []string{home, found, shopPage(shop), shopPage(shop), shopPage(shop)}, 4, "0 controls"},
		"a like control appeared": {recipe, []string{home, twice, twice, twice, twice}, 4, "2 controls"},
		"another site":            {recipe, []string{elsewhere, elsewhere, elsewhere}, 2, "other.test"},
		"a step failed":           {recipe, []string{home, "!the field is read-only"}, 2, "failed"},
		"a CAPTCHA":               {recipe, []string{raw(`,"challenge":{"kind":"captcha"}`)}, 2, "CAPTCHA"},
		"an error page":           {recipe, []string{raw(`,"status":503`)}, 2, "503"},
		"a dialog":                {recipe, []string{raw(`,"dialog_open":{"type":"confirm"}`)}, 2, "dialog"},
		"a sign-in":               {signIn, []string{home}, 2, "sign_in"},
		"a text never came":       {waitFor, []string{home, raw(`,"wait_met":false`)}, 2, "waits for"},
	} {
		turns, stop, _ := replay(t, tc.recipe, tc.answers...)
		if stop.Done || stop.Step != tc.step || !strings.Contains(stop.Reason, tc.reason) {
			t.Errorf("%s: stop = %+v after %v, want step %d for %q", name, stop, turns, tc.step, tc.reason)
		}
	}
	// A control named only in the page's text is no control.
	if _, stop := NextReplay([]RecipeStep{{Tool: "click", Target: &RecipeTarget{Host: "shop.test", Role: "button", Name: "Order", N: 1, Count: 1}}},
		[]Step{ran("recipe_1_wait2", "wait", nil, shopPage(shop), false)}); stop == nil {
		t.Error("a repeat clicked a control the page only wrote about")
	}
	if use, _ := NextReplay(recipe[1:2], nil); use == nil || use.Name != "snapshot" {
		t.Errorf("a repeat on an open page starts with %+v, want a look at it", use)
	}
}

// A repeat that the model finished saves as a recipe again, without the
// repeat's own looks and waits.
func TestRepeatSavesAsARecipe(t *testing.T) {
	recipe, _ := NewRecipe(savedRun())
	home := shopPage(shop, "searchbox|Search")
	_, stop, history := replay(t, recipe[1:2], home, home)
	if !stop.Done {
		t.Fatalf("stop = %+v", stop)
	}
	history = append(history, ran("t9", "press", map[string]any{"key": "Enter"}, home, false))
	again, err := NewRecipe(history)
	if err != nil || len(again) != 2 || again[0].Tool != "type" || again[1].Tool != "press" {
		t.Fatalf("saved again = %+v, %v", again, err)
	}
}

func TestReplayedTurnsReadByBothProviders(t *testing.T) {
	recipe, _ := NewRecipe(savedRun())
	use, _ := NextReplay(recipe, nil)
	for provider, build := range map[string]func(Input) ([]byte, error){
		api.OutboundAIProviderAnthropic: Request, api.OutboundAIProviderOpenAI: OpenAIRequest} {
		content, err := TurnContent(provider, *use)
		if err != nil {
			t.Fatal(err)
		}
		uses, err := ToolUses(content)
		if err != nil || len(uses) != 1 || uses[0].ID != use.ID || uses[0].Name != "navigate" || string(uses[0].Input) != string(use.Input) {
			t.Fatalf("%s's turn reads as %+v, %v", provider, uses, err)
		}
		body, err := build(Input{Model: "m", Goal: "order it", View: api.SandboxBrowserRunViewText, Confirm: api.SandboxBrowserRunConfirmAsk,
			StartURL: shop, Steps: []Step{{Content: content, Results: []Result{{ToolUseID: use.ID, Text: "URL: x"}}}},
			Replay: &ReplayStop{Step: 2, Reason: "gone"}})
		if err != nil || !strings.Contains(string(body), "stopped at saved step 2") || strings.Contains(string(body), "Start with navigate") {
			t.Errorf("%s's request = %s, %v", provider, body, err)
		}
	}
}

// adr: 20261226110000 §1 — a batch's inputs must match these names.
func TestPlaceholders(t *testing.T) {
	r := Recipe{Goal: "Find {{product}} for {{who}} in {{ not one }}", StartURL: "https://shop.test/{{shop:path}}?q={{product:query}}"}
	if got := r.Placeholders(); !slices.Equal(got, []string{"product", "shop", "who"}) {
		t.Errorf("placeholders = %v", got)
	}
}
