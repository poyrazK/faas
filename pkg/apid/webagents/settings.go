package webagents

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/aiprices"
	"github.com/onebox-faas/faas/pkg/webagent"
)

// settingsChange checks a change and returns the function that applies it to
// the stored settings.
func settingsChange(req api.WebAgentSettingsChange) (func(json.RawMessage) (json.RawMessage, error), error) {
	if err := checkChange(&req); err != nil {
		return nil, err
	}
	return func(stored json.RawMessage) (json.RawMessage, error) {
		var settings api.WebAgentSettings
		if err := json.Unmarshal(stored, &settings); err != nil {
			return nil, fmt.Errorf("read settings: %w", err)
		}
		set(&settings.Name, req.Name)
		set(&settings.Greeting, req.Greeting)
		set(&settings.Color, req.Color)
		set(&settings.Instructions, req.Instructions)
		set(&settings.Model, req.Model)
		set(&settings.AllowedOrigins, req.AllowedOrigins)
		set(&settings.Answers, req.Answers)
		return json.Marshal(settings)
	}, nil
}

func set[T any](to, from *T) {
	if from != nil {
		*to = *from
	}
}

// checkChange refuses what the agent could not use, and spells the rest as it
// is stored.
func checkChange(req *api.WebAgentSettingsChange) error {
	for _, field := range []struct {
		name     string
		value    *string
		max      int
		oneLine  bool
		counting func(string) int
	}{
		{"name", req.Name, api.WebAgentNameMaxChars, true, utf8.RuneCountInString},
		{"greeting", req.Greeting, api.WebAgentGreetingMaxChars, false, utf8.RuneCountInString},
		{"instructions", req.Instructions, api.WebAgentInstructionsMaxBytes, false, func(s string) int { return len(s) }},
	} {
		if field.value == nil {
			continue
		}
		*field.value = strings.TrimSpace(*field.value)
		if n := field.counting(*field.value); n > field.max {
			return invalid("%s is %d long; the limit is %d", field.name, n, field.max)
		}
		if err := checkText(field.name, *field.value, field.oneLine); err != nil {
			return err
		}
	}
	if req.Color != nil && *req.Color != "" && !webagent.ValidColor(*req.Color) {
		return invalid("color must look like #1f6feb")
	}
	if req.Model != nil && *req.Model != "" {
		if err := checkModel(*req.Model); err != nil {
			return err
		}
	}
	if req.AllowedOrigins != nil {
		if err := checkOrigins(req.AllowedOrigins); err != nil {
			return err
		}
	}
	if req.Answers != nil {
		return checkAnswers(*req.Answers)
	}
	return nil
}

func checkText(name, value string, oneLine bool) error {
	bad := func(r rune) bool { return unicode.IsControl(r) && (oneLine || r != '\n' && r != '\t' && r != '\r') }
	if !utf8.ValidString(value) || strings.ContainsFunc(value, bad) {
		return invalid("%s has characters that are not text", name)
	}
	return nil
}

// checkModel accepts the models whose calls the AI gateway can price: a daily
// cost cap refuses every other one.
func checkModel(model string) error {
	if _, ok := aiprices.Default().Lookup(api.OutboundAIProviderAnthropic, model); !ok || !strings.HasPrefix(model, "claude-") {
		return invalid("model %q is not a Claude model the AI gateway has a price for; see gregale ai prices", model)
	}
	return nil
}

func checkOrigins(origins *[]string) error {
	out := make([]string, 0, len(*origins))
	for _, site := range *origins {
		origin, ok := webagent.SiteOrigin(site)
		if !ok {
			return invalid("allowed_origins has %q, which is not a site such as https://www.example.com", site)
		}
		if !slices.Contains(out, origin) {
			out = append(out, origin)
		}
	}
	if len(out) > api.WebAgentOriginsMax {
		return invalid("allowed_origins has %d sites; the limit is %d", len(out), api.WebAgentOriginsMax)
	}
	*origins = out
	return nil
}

func checkAnswers(answers []api.WebAgentAnswer) error {
	if len(answers) > api.WebAgentAnswersMax {
		return invalid("answers has %d entries; the limit is %d", len(answers), api.WebAgentAnswersMax)
	}
	total := 0
	for i := range answers {
		a := &answers[i]
		a.Question, a.Answer = strings.TrimSpace(a.Question), strings.TrimSpace(a.Answer)
		if a.Question == "" || a.Answer == "" {
			return invalid("answers[%d] needs a question and an answer", i)
		}
		if err := checkText(fmt.Sprintf("answers[%d]", i), a.Question+a.Answer, false); err != nil {
			return err
		}
		total += len(a.Question) + len(a.Answer)
	}
	if total > api.WebAgentAnswersMaxBytes {
		return invalid("answers hold %d bytes; the limit is %d", total, api.WebAgentAnswersMaxBytes)
	}
	return nil
}
