// adr: 20261228090000
package gregalemanifest

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// A rule compares what the file says: numbers keep every digit and a date
// stays the text it is, and writing the value reads back as the same.
func TestAgentToolValue(t *testing.T) {
	for in, want := range map[string]string{
		"2026-12-31":                 `"2026-12-31"`,
		`"2026-12-31"`:               `"2026-12-31"`,
		"1234567890123456789":        `1234567890123456789`,
		"123456789012345678901234":   `123456789012345678901234`,
		"0.10":                       `0.10`,
		`"50"`:                       `"50"`,
		"true":                       `true`,
		`"true"`:                     `"true"`,
		"EU":                         `"EU"`,
		"[1234567890123456789, 2]":   `[1234567890123456789,2]`,
		`["2026-12-31", "a: b", ""]`: `["2026-12-31","a: b",""]`,
	} {
		var got AgentToolValue
		if err := yaml.Unmarshal([]byte(in), &got); err != nil || string(got) != want {
			t.Errorf("%s: got %s %v, want %s", in, got, err, want)
			continue
		}
		text, err := yaml.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var back AgentToolValue
		if err := yaml.Unmarshal(text, &back); err != nil || string(back) != want {
			t.Errorf("%s was written as %q, which reads as %s %v", want, strings.TrimSpace(string(text)), back, err)
		}
	}
	for _, in := range []string{"0x10", "1_000", ".5", ".inf", "{a: 1}", "[[1]]", "[~]"} {
		var got AgentToolValue
		if err := yaml.Unmarshal([]byte(in), &got); err == nil {
			t.Errorf("%s accepted as %s", in, got)
		}
	}
}
