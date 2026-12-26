package desktoprun

// Recipes (ADR-20261226090000): the steps of a browser run that succeeded,
// played again without the model. outboundd writes each saved step as the
// turn the model would have written, so agentd, the results and a wait for a
// person work as in any run, and the model can take over at any step with
// the whole history before it.

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// RecipeStep is one saved tool call. Input is the call's input without its
// ref: a ref is good for one page only, so Target says which control it was.
type RecipeStep struct {
	Tool   string         `json:"tool"`
	Input  map[string]any `json:"input"`
	Target *RecipeTarget  `json:"target,omitempty"`
}

// RecipeTarget is a control by what a person sees of it: the Nth of the
// page's Count controls with this role and name, on this host.
type RecipeTarget struct {
	Host  string `json:"host"`
	Role  string `json:"role"`
	Name  string `json:"name"`
	Frame string `json:"frame,omitempty"`
	N     int    `json:"n"`
	Count int    `json:"count"`
}

// recipeIDPrefix marks a turn a recipe wrote: recipe_<step>_<what>, with
// steps from 1.
const recipeIDPrefix = "recipe_"

// What a recipe's turn does.
const (
	recipeRun  = "run"
	recipeLook = "look"
	recipeWait = "wait"
)

// recipeWaits are the seconds a repeat waits for a control the page does
// not show yet: the model's own thinking time gave the first run's pages
// that long to load.
var recipeWaits = []int{2, 5}

// recipePersonSteps are the requests for a person a repeat makes again. The
// rest (a sign-in, a code, a CAPTCHA) depend on the page, so the model looks.
var recipePersonSteps = []string{"confirmation", "payment"}

// textInputs are a tool's inputs that hold text a recipe input may fill.
var textInputs = []string{"url", "text", "dialog_text", "values"}

type recipeElement struct {
	Ref   int    `json:"ref"`
	Role  string `json:"role"`
	Name  string `json:"name"`
	Frame string `json:"frame"`
}

// recipePage is what a repeat reads of a page as the model got it.
type recipePage struct {
	host     string
	elements []recipeElement
	// listed is set when the text is a page.
	listed     bool
	status     int
	challenge  bool
	dialogOpen bool
	waitUnmet  bool
}

// readRecipePage reads BrowserPage's text back. Only the lines before
// "Text:" count: the page's own words come after it.
func readRecipePage(text string) recipePage {
	var p recipePage
	inControls := false
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\n")
		if inControls && strings.HasPrefix(line, "  {") {
			var e recipeElement
			if json.Unmarshal([]byte(strings.TrimSpace(line)), &e) == nil && e.Ref > 0 {
				p.elements = append(p.elements, e)
			}
			continue
		}
		switch {
		case line == "Text:":
			return p
		case line == "Controls:":
			inControls = true
		case strings.HasPrefix(line, "URL: ") && !p.listed:
			p.listed = true
			if u, err := url.Parse(strings.TrimPrefix(line, "URL: ")); err == nil {
				p.host = u.Hostname()
			}
		case strings.HasPrefix(line, "HTTP status: "):
			p.status, _ = strconv.Atoi(strings.TrimPrefix(line, "HTTP status: "))
		case strings.HasPrefix(line, "The page shows a CAPTCHA"):
			p.challenge = true
		case strings.HasPrefix(line, "A dialog is open"):
			p.dialogOpen = true
		case strings.HasPrefix(line, "The wait ended before"):
			p.waitUnmet = true
		}
	}
	return p
}

func (p recipePage) like(role, name, frame string) []recipeElement {
	var out []recipeElement
	for _, e := range p.elements {
		if e.Role == role && e.Name == name && e.Frame == frame {
			out = append(out, e)
		}
	}
	return out
}

// target is the page's control ref as a recipe keeps it.
func (p recipePage) target(ref int) (*RecipeTarget, bool) {
	at := slices.IndexFunc(p.elements, func(e recipeElement) bool { return e.Ref == ref })
	if at < 0 {
		return nil, false
	}
	e := p.elements[at]
	same := p.like(e.Role, e.Name, e.Frame)
	n := slices.IndexFunc(same, func(s recipeElement) bool { return s.Ref == ref })
	return &RecipeTarget{Host: p.host, Role: e.Role, Name: e.Name, Frame: e.Frame, N: n + 1, Count: len(same)}, true
}

// find is the ref of t on the page, or why it has none. Another number of
// controls with the same name is another page, not a control to guess at.
func (p recipePage) find(t RecipeTarget) (int, string) {
	if p.host != t.Host {
		return 0, "the page is on " + orNone(p.host) + ", not " + orNone(t.Host)
	}
	same := p.like(t.Role, t.Name, t.Frame)
	if len(same) != t.Count || t.N < 1 || t.N > len(same) {
		return 0, fmt.Sprintf("the page has %d controls %s %q, not %d", len(same), t.Role, t.Name, t.Count)
	}
	return same[t.N-1].Ref, ""
}

func orNone(s string) string {
	if s == "" {
		return "no site"
	}
	return s
}

// NewRecipe is the steps of a succeeded run in the text view: every call
// that worked, without the ones that only read the page.
func NewRecipe(steps []Step) ([]RecipeStep, error) {
	var out []RecipeStep
	var last recipePage
	for i, st := range steps {
		uses, err := ToolUses(st.Content)
		if err != nil {
			return nil, err
		}
		for _, u := range uses {
			at := slices.IndexFunc(st.Results, func(r Result) bool { return r.ToolUseID == u.ID })
			if at < 0 || st.Results[at].IsError {
				continue
			}
			before := last
			if p := readRecipePage(st.Results[at].Text); p.listed {
				last = p
			}
			_, what, played := recipeTurnID(u.ID)
			if u.Name == "snapshot" || u.Name == ToolScreenshot || played && what != recipeRun {
				continue
			}
			if u.Toolset != "" || !browserToolNamed(u.Name) {
				return nil, fmt.Errorf("step %d used %s, which a recipe cannot repeat", i+1, u.Name)
			}
			step := RecipeStep{Tool: u.Name, Input: map[string]any{}}
			if json.Unmarshal(u.Input, &step.Input) != nil || step.Input == nil {
				return nil, fmt.Errorf("step %d's input could not be read", i+1)
			}
			if BrowserRefTool(u.Name) {
				ref, _ := step.Input["ref"].(float64)
				t, ok := before.target(int(ref))
				if !ok {
					return nil, fmt.Errorf("step %d used a control the page before it does not list", i+1)
				}
				step.Target = t
				delete(step.Input, "ref")
			}
			out = append(out, step)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the run did nothing a recipe could repeat")
	}
	return out, nil
}

func browserToolNamed(name string) bool {
	return name == ToolTypeSecret || slices.ContainsFunc(browserTools, func(t browserTool) bool { return t.name == name })
}

// RecipeCredentials is the sorted names of the typed credentials steps enter.
func RecipeCredentials(steps []RecipeStep) []string {
	names := map[string]bool{}
	for _, st := range steps {
		if name, _ := st.Input["name"].(string); st.Tool == ToolTypeSecret && name != "" {
			names[name] = true
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// ReplayStop is where a repeat ends: Done after its last step, or at the
// step, from 1, that no longer fits the page and why.
type ReplayStop struct {
	Done   bool
	Step   int
	Reason string
}

// NextReplay is the recipe's next turn after the run's steps so far, or
// where the repeat stops. The steps say how far it got, so any worker can
// take the run over.
func NextReplay(recipe []RecipeStep, history []Step) (*ToolUse, *ReplayStop) {
	next, waits, looked := 0, 0, false
	var page recipePage
	if len(history) > 0 {
		st := history[len(history)-1]
		uses, err := ToolUses(st.Content)
		if err != nil || len(uses) != 1 || len(st.Results) != 1 {
			return nil, &ReplayStop{Step: 1, Reason: "the last step could not be read"}
		}
		n, what, played := recipeTurnID(uses[0].ID)
		if !played {
			return nil, &ReplayStop{Step: 1, Reason: "the model has already taken over"}
		}
		if st.Results[0].IsError {
			return nil, &ReplayStop{Step: n, Reason: "the step failed"}
		}
		page = readRecipePage(st.Results[0].Text)
		switch {
		case what == recipeRun && page.waitUnmet:
			return nil, &ReplayStop{Step: n, Reason: "the page did not show the text the step waits for"}
		case what == recipeRun:
			next = n
		case what == recipeLook:
			next, looked = n-1, true
		default:
			next = n - 1
			waits, _ = strconv.Atoi(strings.TrimPrefix(what, recipeWait))
		}
	}
	at := min(next+1, len(recipe))
	switch {
	case page.challenge:
		return nil, &ReplayStop{Step: at, Reason: "the page shows a CAPTCHA"}
	case page.status >= 400:
		return nil, &ReplayStop{Step: at, Reason: fmt.Sprintf("the page answered HTTP status %d", page.status)}
	case page.dialogOpen && (next >= len(recipe) || recipe[next].Tool != "answer_dialog"):
		return nil, &ReplayStop{Step: at, Reason: "a dialog is open on the page"}
	case next >= len(recipe):
		return nil, &ReplayStop{Done: true, Step: len(recipe)}
	}
	step := recipe[next]
	if step.Tool == ToolRequestHelp {
		if reason, _ := step.Input["reason"].(string); !slices.Contains(recipePersonSteps, reason) {
			return nil, &ReplayStop{Step: at, Reason: "the saved run asked a person here (" + reason + ")"}
		}
	}
	input := maps.Clone(step.Input)
	if input == nil {
		input = map[string]any{}
	}
	if step.Target != nil {
		if !page.listed {
			if looked {
				return nil, &ReplayStop{Step: at, Reason: "the page could not be read"}
			}
			return recipeTurn(at, recipeLook, "snapshot", map[string]any{"max_chars": api.SandboxBrowserSnapshotDefaultChars}), nil
		}
		ref, why := page.find(*step.Target)
		if why != "" {
			if waits < len(recipeWaits) {
				return recipeTurn(at, recipeWait+strconv.Itoa(waits+1), "wait", map[string]any{"seconds": recipeWaits[waits]}), nil
			}
			return nil, &ReplayStop{Step: at, Reason: why}
		}
		input["ref"] = ref
	}
	return recipeTurn(at, recipeRun, step.Tool, input), nil
}

func recipeTurn(step int, what, tool string, input map[string]any) *ToolUse {
	raw, _ := json.Marshal(input)
	return &ToolUse{ID: recipeIDPrefix + strconv.Itoa(step) + "_" + what, Name: tool, Input: raw}
}

// recipeTurnID reads a recipe's turn's ID; ok is false for the model's own.
func recipeTurnID(id string) (step int, what string, ok bool) {
	rest, ok := strings.CutPrefix(id, recipeIDPrefix)
	if !ok {
		return 0, "", false
	}
	n, what, _ := strings.Cut(rest, "_")
	step, err := strconv.Atoi(n)
	return step, what, err == nil && step > 0 && what != ""
}

// TurnContent is a tool call as the turn of the provider's model, which is
// how the model reads it if it takes over.
func TurnContent(provider string, u ToolUse) (json.RawMessage, error) {
	if provider == api.OutboundAIProviderOpenAI {
		return json.Marshal([]any{map[string]any{"type": "function_call", "call_id": u.ID, "name": u.Name, "arguments": string(u.Input)}})
	}
	return json.Marshal([]any{map[string]any{"type": "tool_use", "id": u.ID, "name": u.Name, "input": u.Input}})
}

// replayNote tells the model what happened before its first turn.
func (in Input) replayNote() string {
	switch {
	case in.Replay == nil:
		return ""
	case in.Replay.Done:
		return "\n\nThe steps so far repeated a saved run of this goal, without you. All of them ran. Check on the page that the goal is reached, do what is still missing, and answer."
	}
	return fmt.Sprintf("\n\nThe steps so far repeated a saved run of this goal, without you. They stopped at saved step %d because it no longer fits the page. "+
		"Go on from the page as it is now, and do not repeat a step that already took effect.", in.Replay.Step)
}

// Recipe inputs: a value of the saved run becomes {{name}} in the goal, the
// text it typed, its URLs and its controls' names. In a URL the placeholder
// says which part it is in, for its encoding.

type recipeForm struct{ find, placeholder string }

func recipeForms(values map[string]string, inURL bool) []recipeForm {
	var forms []recipeForm
	for _, name := range slices.Sorted(maps.Keys(values)) {
		v := values[name]
		if !inURL {
			forms = append(forms, recipeForm{v, "{{" + name + "}}"})
			continue
		}
		for _, enc := range []string{url.QueryEscape(v), url.PathEscape(v), v} {
			forms = append(forms, recipeForm{enc, name})
		}
	}
	// The longest value first, so one inside another does not split it.
	slices.SortStableFunc(forms, func(a, b recipeForm) int { return len(b.find) - len(a.find) })
	return forms
}

// abstract puts the inputs' placeholders in s and notes which it used.
func abstract(s string, values map[string]string, inURL bool, used map[string]bool) string {
	forms := recipeForms(values, inURL)
	var b strings.Builder
	for i := 0; i < len(s); {
		f, ok := recipeForm{}, false
		for _, c := range forms {
			if strings.HasPrefix(s[i:], c.find) && wholeWord(s, i, i+len(c.find)) {
				f, ok = c, true
				break
			}
		}
		if !ok {
			_, n := utf8.DecodeRuneInString(s[i:])
			b.WriteString(s[i : i+n])
			i += n
			continue
		}
		placeholder, name := f.placeholder, strings.Trim(f.placeholder, "{}")
		if inURL {
			part := ":path"
			switch {
			case i == 0:
				part = ""
			case strings.ContainsAny(s[:i], "?#"):
				part = ":query"
			}
			placeholder = "{{" + name + part + "}}"
		}
		used[name] = true
		b.WriteString(placeholder)
		i += len(f.find)
	}
	return b.String()
}

// wholeWord reports whether s[from:to] does not cut a word or a number.
func wholeWord(s string, from, to int) bool {
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	before, _ := utf8.DecodeLastRuneInString(s[:from])
	first, _ := utf8.DecodeRuneInString(s[from:to])
	last, _ := utf8.DecodeLastRuneInString(s[from:to])
	after, _ := utf8.DecodeRuneInString(s[to:])
	cutsStart := from > 0 && word(before) && word(first)
	cutsEnd := to < len(s) && word(last) && word(after)
	return !cutsStart && !cutsEnd
}

// render fills s's placeholders. It is one pass, so a value that looks like
// a placeholder stays as it is.
func render(s string, values map[string]string) string {
	pairs := make([]string, 0, len(values)*6)
	for _, name := range slices.Sorted(maps.Keys(values)) {
		v := values[name]
		pairs = append(pairs, "{{"+name+"}}", v, "{{"+name+":query}}", url.QueryEscape(v), "{{"+name+":path}}", url.PathEscape(v))
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// Recipe is a saved run: its goal, first page and steps, with placeholders
// for its inputs.
type Recipe struct {
	Goal     string
	StartURL string
	Steps    []RecipeStep
}

// Abstract is r with placeholders for the values the saved run used. unused
// names an input whose value none of the steps has.
func (r Recipe) Abstract(values map[string]string) (out Recipe, unused string) {
	used, goalOnly := map[string]bool{}, map[string]bool{}
	out = r.mapped(func(s string, inURL bool) string { return abstract(s, values, inURL, used) },
		func(s string) string { return abstract(s, values, false, used) })
	out.Goal = abstract(r.Goal, values, false, goalOnly)
	for _, name := range slices.Sorted(maps.Keys(values)) {
		if !used[name] {
			return out, name
		}
	}
	return out, ""
}

// Render is r for one run, its placeholders filled with values.
func (r Recipe) Render(values map[string]string) Recipe {
	out := r.mapped(func(s string, _ bool) string { return render(s, values) },
		func(s string) string { return controlName(render(s, values)) })
	out.Goal = render(r.Goal, values)
	return out
}

func (r Recipe) mapped(text func(s string, inURL bool) string, name func(string) string) Recipe {
	out := Recipe{Goal: r.Goal, StartURL: text(r.StartURL, true), Steps: make([]RecipeStep, 0, len(r.Steps))}
	for _, st := range r.Steps {
		st.Input = maps.Clone(st.Input)
		for _, key := range textInputs {
			switch v := st.Input[key].(type) {
			case string:
				st.Input[key] = text(v, key == "url")
			case []any:
				list := slices.Clone(v)
				for i, item := range list {
					if s, ok := item.(string); ok {
						list[i] = text(s, false)
					}
				}
				st.Input[key] = list
			}
		}
		if st.Target != nil {
			t := *st.Target
			t.Name = name(t.Name)
			st.Target = &t
		}
		out.Steps = append(out.Steps, st)
	}
	return out
}

// controlNameMax is how much of a control's name a snapshot keeps, in
// UTF-16 units as the page's script counts.
const controlNameMax = 100

// controlName is s as a snapshot writes a control's name.
func controlName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if u := utf16.Encode([]rune(s)); len(u) > controlNameMax {
		s = string(utf16.Decode(u[:controlNameMax]))
	}
	return s
}

var placeholder = regexp.MustCompile(`\{\{([a-z][a-z0-9_]{0,39})(?::query|:path)?\}\}`)

// Placeholders is the sorted names of r's goal and first page's placeholders.
func (r Recipe) Placeholders() []string {
	names := map[string]bool{}
	for _, m := range placeholder.FindAllStringSubmatch(r.Goal+"\n"+r.StartURL, -1) {
		names[m[1]] = true
	}
	return slices.Sorted(maps.Keys(names))
}
