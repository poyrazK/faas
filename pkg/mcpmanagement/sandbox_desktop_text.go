package mcpmanagement

// Text on the screen (ADR-20261124075005 amendment 25): the screenshot
// tool's find_text reads the screen's English text with Tesseract in the
// guest and answers where a text is, and the act tool's clicks take text
// in place of x and y, clicking the middle of the one place it is. Places
// are in the answered screenshot's pixels, scaled as it is.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/desktopscale"
)

// The tools' descriptions' word on text; the eval's no-text variant leaves
// them out.
const (
	desktopShotTextNote = " find_text answers where a text is on the screen, read by OCR (English): each place's box and center_x, center_y in the screenshot's pixels."
	desktopActTextNote  = " A click kind with text in place of x and y clicks the middle of the one place that text is on the screen; it fails naming the places when the text is not there or is there more than once."
)

// desktopEvalNoText is the eval's no-text variant (DesktopEvalOptions.NoText):
// the tools without find_text and clicks by text, as before amendment 25.
func desktopEvalNoText(shotSchema, actSchema *jsonschema.Schema, shotDescription, actDescription *string,
	shot func(context.Context, screenshotSandboxDesktopArgs) (any, error),
	act func(context.Context, actSandboxDesktopArgs) (any, error),
) (func(context.Context, screenshotSandboxDesktopArgs) (any, error), func(context.Context, actSandboxDesktopArgs) (any, error)) {
	*shotDescription = strings.Replace(*shotDescription, desktopShotTextNote, "", 1)
	*actDescription = strings.Replace(*actDescription, desktopActTextNote, "", 1)
	delete(shotSchema.Properties, "find_text")
	if text := actSchema.Properties["text"]; text != nil {
		text.Description, _, _ = strings.Cut(text.Description, "; or, for a click kind")
	}
	if steps := actSchema.Properties["steps"]; steps != nil && steps.Items != nil {
		if text := steps.Items.Properties["text"]; text != nil {
			text.Description = strings.Replace(text.Description, ", or the text a click kind without x and y clicks", "", 1)
		}
	}
	noText := invalid("invalid_argument", "this desktop finds no text; give x and y")
	clicksText := func(action, text string, x *int) bool {
		return text != "" && x == nil && strings.HasSuffix(action, "click")
	}
	return func(ctx context.Context, a screenshotSandboxDesktopArgs) (any, error) {
			if a.FindText != "" {
				return nil, noText
			}
			return shot(ctx, a)
		}, func(ctx context.Context, a actSandboxDesktopArgs) (any, error) {
			if clicksText(a.Action, a.Text, a.X) {
				return nil, noText
			}
			for _, st := range a.Steps {
				if clicksText(st.Action, st.Text, st.X) {
					return nil, noText
				}
			}
			return act(ctx, a)
		}
}

// desktopTextQuery checks a text to find: one line of 1 to
// SandboxDesktopFindTextMaxChars characters.
func desktopTextQuery(text, what string) error {
	n := utf8.RuneCountInString(text)
	bad := strings.TrimSpace(text) == "" || n > api.SandboxDesktopFindTextMaxChars || !utf8.ValidString(text) ||
		strings.IndexFunc(text, unicode.IsControl) >= 0
	if bad {
		return invalid("invalid_argument", fmt.Sprintf("%s must be one line of 1 to %d characters", what, api.SandboxDesktopFindTextMaxChars))
	}
	return nil
}

// desktopClickTextArgv is gregale-desktop click-text for a click action
// with text and no point.
func desktopClickTextArgv(a actSandboxDesktopArgs) ([][]string, error) {
	if a.Action == "move" {
		return nil, invalid("invalid_argument", "move needs x and y")
	}
	if a.ToX != nil || a.ToY != nil || a.Button != "" || len(a.Keys) > 0 {
		return nil, invalid("invalid_argument", a.Action+" takes text, or x and y, and nothing else")
	}
	if err := desktopTextQuery(a.Text, a.Action+"'s text"); err != nil {
		return nil, err
	}
	argv := []string{"click-text"}
	switch a.Action {
	case "double_click":
		argv = append(argv, "--double")
	case "triple_click":
		argv = append(argv, "--triple")
	case "right_click":
		argv = append(argv, "--button", "right")
	case "middle_click":
		argv = append(argv, "--button", "middle")
	}
	return [][]string{append(argv, "--", a.Text)}, nil
}

// desktopFindText runs find-text for q on the desktop id.
func (m *management) desktopFindText(ctx context.Context, id, q string) (desktopscale.TextAnswer, error) {
	if err := desktopTextQuery(q, "find_text"); err != nil {
		return desktopscale.TextAnswer{}, err
	}
	out, err := m.desktopRun(ctx, id, []string{"find-text", "--", q}, desktopTextOutputMax)
	if err != nil {
		return desktopscale.TextAnswer{}, err
	}
	answer, ok := desktopscale.ParseTextAnswer(out)
	if !ok {
		return desktopscale.TextAnswer{}, invalid("invalid_response", "the desktop answered unreadable text matches")
	}
	if answer.Matches == nil {
		answer.Matches = []desktopscale.TextMatch{}
	}
	return answer, nil
}

// scaleDesktopTextAnswerOf is find_text's answer for the screenshot of the
// w x h screen, scaled down with it when scale; its matches always listed,
// none as [].
func scaleDesktopTextAnswerOf(a desktopscale.TextAnswer, w, h int, scale bool) map[string]any {
	if scale {
		if b, err := json.Marshal(a); err == nil {
			if scaled, ok := desktopscale.ParseTextAnswer(desktopscale.TextOutput(string(b), w, h)); ok {
				a = scaled
			}
		}
	}
	matches := a.Matches
	if matches == nil {
		matches = []desktopscale.TextMatch{}
	}
	out := map[string]any{"query": a.Query, "screen": a.Screen, "matches": matches}
	if a.More > 0 {
		out["more"] = a.More
	}
	return out
}

// scaleDesktopTextValue rewrites the places an act answer's output, step
// outputs and error name for a scaled screenshot of the w x h screen.
func scaleDesktopTextValue(value map[string]any, w, h int) {
	if s, ok := value["output"].(string); ok {
		value["output"] = desktopscale.TextOutput(s, w, h)
	}
	if outputs, ok := value["step_outputs"].([]map[string]any); ok {
		for _, o := range outputs {
			if s, ok := o["output"].(string); ok {
				o["output"] = desktopscale.TextOutput(s, w, h)
			}
		}
	}
	if s, ok := value["error"].(string); ok {
		value["error"] = desktopscale.TextError(s, w, h)
	}
}

// scaleDesktopTextError rewrites the places a click by text's refusal
// names for a scaled screenshot of the w x h screen.
func scaleDesktopTextError(err error, w, h int) error {
	var in *inputError
	if !errors.As(err, &in) || in.code != "desktop_failed" {
		return err
	}
	if msg := desktopscale.TextError(in.message, w, h); msg != in.message {
		return invalid(in.code, msg)
	}
	return err
}
