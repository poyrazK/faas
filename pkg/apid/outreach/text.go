package outreach

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Variables a text may use, as {{name}} (§6).
const (
	VarCustomer = "customer"
	VarPlan     = "plan"
	VarLink     = "link"
	VarDate     = "date"
)

// Facts fill a message's text. Plan is set for an upgrade and EndsAt for a
// trial. Link opens the customer's plan page, empty when it cannot choose
// one. StopURL is always set.
type Facts struct {
	Customer string
	Plan     string
	EndsAt   time.Time
	Link     string
	StopURL  string
}

// builtin is a trigger's own text and the variables it has. noLink replaces
// body for a customer that cannot choose a plan.
type builtin struct {
	title, body, noLink string
	vars                []string
}

var builtins = map[string]builtin{
	state.CustomerOutreachTrialEnding: {
		title:  "Your trial ends on {{date}}",
		body:   "Hello {{customer}},\n\nYour trial ends on {{date}}. To keep what you use now, choose a plan before then:\n\n{{link}}",
		noLink: "Hello {{customer}},\n\nYour trial ends on {{date}}. To keep what you use now, contact us before then.",
		vars:   []string{VarCustomer, VarDate, VarLink},
	},
	state.CustomerOutreachStatementOverdue: {
		title: "You have an overdue invoice",
		body: "Hello {{customer}},\n\nAn invoice on your account is past its due date. Please pay it, or contact us if something is wrong with it. " +
			"If you have already paid, you can ignore this email.",
		vars: []string{VarCustomer},
	},
	state.CustomerOutreachUpgrade: {
		title: "You keep reaching your plan's limits",
		body: "Hello {{customer}},\n\nSome of your recent requests were refused because they went past what your plan includes. " +
			"The {{plan}} plan covers them. You can change your plan here:\n\n{{link}}",
		vars: []string{VarCustomer, VarPlan, VarLink},
	},
	state.CustomerOutreachHealthDrop: {
		title: "Is everything working for you?",
		body: "Hello {{customer}},\n\nYour recent use of our service looks different from usual, so we wanted to check in. " +
			"If something is not working or you need help, let us know.",
		vars: []string{VarCustomer},
	},
}

// stopLine precedes the stop link every message ends with (§5).
const stopLine = "\n\nTo stop these emails: "

var variable = regexp.MustCompile(`\{\{([^{}]*)\}\}`)

// Builtin is the trigger's own title and body.
func Builtin(trigger string) (title, body string) {
	b := builtins[trigger]
	return b.title, b.body
}

// Variables lists what a text of the trigger may use.
func Variables(trigger string) []string { return slices.Clone(builtins[trigger].vars) }

// CheckText reports why the owner's title or body for the trigger cannot be
// used; an empty one uses the built-in text. A text that passes fits the
// Auth app's limits for every customer.
func CheckText(trigger, title, body string) error {
	b, ok := builtins[trigger]
	if !ok {
		return fmt.Errorf("unknown trigger %q", trigger)
	}
	if utf8.RuneCountInString(title) > api.CustomerOutreachMaxTitleChars {
		return fmt.Errorf("the title has more than %d characters", api.CustomerOutreachMaxTitleChars)
	}
	if strings.ContainsFunc(title, unicode.IsControl) {
		return fmt.Errorf("the title must be one line")
	}
	if len(body) > api.CustomerOutreachMaxBodyBytes {
		return fmt.Errorf("the body has more than %d bytes", api.CustomerOutreachMaxBodyBytes)
	}
	for _, text := range []string{title, body} {
		if !utf8.ValidString(text) || text != "" && strings.TrimSpace(text) == "" {
			return fmt.Errorf("the title and body must be text")
		}
		for _, m := range variable.FindAllStringSubmatch(text, -1) {
			if !slices.Contains(b.vars, m[1]) {
				return fmt.Errorf("{{%s}} is not available here; use {{%s}}", m[1], strings.Join(b.vars, "}}, {{"))
			}
		}
	}
	if strings.Contains(title, "{{"+VarLink+"}}") {
		return fmt.Errorf("{{link}} belongs in the body")
	}
	// The longest customer and plan names are 128 characters of 4 bytes.
	name, link := strings.Repeat("😀", 128), strings.Repeat("x", api.CustomerOutreachMaxLinkBytes)
	longest := Facts{Customer: name, Plan: name, EndsAt: time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC), Link: link}
	if n := len(fill(body, longest)) + len(stopLine) + len(link); n > api.CustomerOutreachMaxMessageBytes {
		return fmt.Errorf("the body can grow to %d bytes with its variables filled in; the limit is %d", n, api.CustomerOutreachMaxMessageBytes)
	}
	return nil
}

// Render is the title and body to send. title and body are the owner's, or
// empty for the built-in ones. An owner's text that needs a link the
// customer does not have is replaced by the built-in one, so that no
// sentence is left without its end.
func Render(trigger, title, body string, f Facts) (string, string, error) {
	b, ok := builtins[trigger]
	if !ok || f.StopURL == "" {
		return "", "", fmt.Errorf("outreach text for %q cannot be made", trigger)
	}
	if title == "" {
		title = b.title
	}
	if body == "" || f.Link == "" && strings.Contains(body, "{{"+VarLink+"}}") {
		body = b.body
		if f.Link == "" && b.noLink != "" {
			body = b.noLink
		}
	}
	if f.Link == "" && strings.Contains(body, "{{"+VarLink+"}}") {
		return "", "", fmt.Errorf("outreach text for %q needs a link", trigger)
	}
	out := fill(body, f) + stopLine + f.StopURL
	if len(out) > api.CustomerOutreachMaxMessageBytes {
		return "", "", fmt.Errorf("outreach text for %q is %d bytes", trigger, len(out))
	}
	return oneLine(fill(title, f)), out, nil
}

// fill replaces every variable once: a customer named "{{link}}" stays so.
func fill(text string, f Facts) string {
	date := ""
	if !f.EndsAt.IsZero() {
		date = f.EndsAt.UTC().Format("January 2, 2006")
	}
	return strings.NewReplacer("{{"+VarCustomer+"}}", f.Customer, "{{"+VarPlan+"}}", f.Plan,
		"{{"+VarLink+"}}", f.Link, "{{"+VarDate+"}}", date).Replace(text)
}

// oneLine makes a title the Auth app accepts: no control characters and at
// most api.CustomerOutreachMaxTitleChars.
func oneLine(title string) string {
	title = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, title)
	if runes := []rune(title); len(runes) > api.CustomerOutreachMaxTitleChars {
		title = string(runes[:api.CustomerOutreachMaxTitleChars-1]) + "…"
	}
	return title
}
