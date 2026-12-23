package api

import "testing"

// adr: 20261222164500 — a customer's model key is sent only to the
// provider's own API, however the seller writes the integration's origin.
func TestAgentModelOfficialOrigin(t *testing.T) {
	for origin, want := range map[string]bool{
		"https://api.openai.com":                 true,
		"https://api.openai.com/":                true,
		"https://API.openai.com/v1":              true,
		"http://api.openai.com":                  false,
		"https://api.openai.com:8443":            false,
		"https://api.openai.com.evil.example":    false,
		"https://api.openai.com@evil.example":    false,
		"https://evil.example/api.openai.com":    false,
		"https://api.openai.com/v1/organization": false,
		"https://api.anthropic.com":              false,
		"":                                       false,
		"://":                                    false,
	} {
		if got := AgentModelOfficialOrigin(AgentModelOpenAI, origin); got != want {
			t.Errorf("openai at %q = %v, want %v", origin, got, want)
		}
	}
	if !AgentModelOfficialOrigin(AgentModelAnthropic, "https://api.anthropic.com") || AgentModelOfficialOrigin("gemini", "https://api.openai.com") {
		t.Error("anthropic must match its own host, and an unknown provider none")
	}
}
