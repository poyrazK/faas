package outreach_test

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/outreach"
	"github.com/onebox-faas/faas/pkg/state"
)

var facts = outreach.Facts{Customer: "Acme", Plan: "Team", EndsAt: time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC),
	Link: "https://plans.example/x", StopURL: "https://stop.example/y"}

// adr: 20261224150000 — §5, §6: every built-in text fills its variables and
// ends with the stop link, and the health one never mentions a score.
func TestBuiltinTexts(t *testing.T) {
	for _, trigger := range state.CustomerOutreachTriggers {
		for _, link := range []string{facts.Link, ""} {
			f := facts
			f.Link = link
			title, body, err := outreach.Render(trigger, "", "", f)
			if trigger == state.CustomerOutreachUpgrade && link == "" {
				if err == nil {
					t.Error("an upgrade without a link was rendered")
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s: %v", trigger, err)
			}
			if strings.Contains(title+body, "{{") || !strings.Contains(body, "Acme") || !strings.HasSuffix(body, "To stop these emails: "+f.StopURL) {
				t.Errorf("%s = %q, %q", trigger, title, body)
			}
			if strings.Contains(strings.ToLower(title+body), "score") {
				t.Errorf("%s mentions a score", trigger)
			}
		}
		title, body := outreach.Builtin(trigger)
		if err := outreach.CheckText(trigger, title, body); err != nil {
			t.Errorf("%s: the built-in text is refused: %v", trigger, err)
		}
	}
	title, _, err := outreach.Render(state.CustomerOutreachTrialEnding, "", "", facts)
	if err != nil || title != "Your trial ends on December 31, 2026" {
		t.Errorf("trial title = %q, %v", title, err)
	}
}

func TestOwnerTexts(t *testing.T) {
	render := func(trigger, title, body string, f outreach.Facts) (string, string) {
		t.Helper()
		title, body, err := outreach.Render(trigger, title, body, f)
		if err != nil {
			t.Fatal(err)
		}
		return title, body
	}
	title, body := render(state.CustomerOutreachUpgrade, "{{plan}} fits you", "Hi {{customer}}: {{link}}", facts)
	if title != "Team fits you" || body != "Hi Acme: https://plans.example/x\n\nTo stop these emails: https://stop.example/y" {
		t.Errorf("text = %q, %q", title, body)
	}
	odd := facts
	odd.Customer = "{{link}}\r\n" + strings.Repeat("é", 200)
	title, body = render(state.CustomerOutreachUpgrade, "For {{customer}}", "Hi {{customer}}", odd)
	if strings.ContainsAny(title, "\r\n") || utf8.RuneCountInString(title) != api.CustomerOutreachMaxTitleChars ||
		!strings.HasPrefix(title, "For {{link}}") || strings.Contains(body, facts.Link) {
		t.Errorf("a customer's name changed the text: %q, %q", title, body)
	}
	noLink := facts
	noLink.Link = ""
	if _, body = render(state.CustomerOutreachTrialEnding, "", "Pick one: {{link}}", noLink); strings.Contains(body, "Pick one") || !strings.Contains(body, "contact us") {
		t.Errorf("text without its link = %q", body)
	}
}

func TestCheckText(t *testing.T) {
	names := strings.Repeat("{{customer}}", 8)
	for name, tc := range map[string]struct {
		trigger, title, body string
		ok                   bool
	}{
		"empty":              {state.CustomerOutreachUpgrade, "", "", true},
		"its variables":      {state.CustomerOutreachTrialEnding, "Until {{date}}", "{{customer}} {{date}} {{link}}", true},
		"another trigger's":  {state.CustomerOutreachHealthDrop, "", "Your {{plan}}", false},
		"misspelled":         {state.CustomerOutreachUpgrade, "", "Hi {{ customer }}", false},
		"link in the title":  {state.CustomerOutreachUpgrade, "{{link}}", "", false},
		"two-line title":     {state.CustomerOutreachUpgrade, "a\nb", "", false},
		"long title":         {state.CustomerOutreachUpgrade, strings.Repeat("a", 151), "", false},
		"blank body":         {state.CustomerOutreachUpgrade, "", " \n", false},
		"longest body":       {state.CustomerOutreachUpgrade, "", strings.Repeat("a", api.CustomerOutreachMaxBodyBytes), true},
		"body over":          {state.CustomerOutreachUpgrade, "", strings.Repeat("a", api.CustomerOutreachMaxBodyBytes+1), false},
		"grows past the max": {state.CustomerOutreachUpgrade, "", names, false},
		"unknown trigger":    {"birthday", "", "", false},
	} {
		if err := outreach.CheckText(tc.trigger, tc.title, tc.body); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
