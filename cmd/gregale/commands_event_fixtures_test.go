package main_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func TestCmdEventsTestOffline(t *testing.T) {
	dir := eventTestDirectory(t)
	const manifest = `event_triggers:
  - source: billing.*
    type: invoice.paid
    schema_versions: [v1]
    filter: '{"data":{"amount":{"$gt":100}}}'
`
	writeEventTestFile(t, filepath.Join(dir, "gregale.yaml"), manifest)
	writeEventTestFile(t, filepath.Join(dir, "events.json"), `[
  {"name":"large invoice","event":{"id":"1","source":"billing.stripe","type":"invoice.paid","schemaversion":"v1","data":{"amount":150}},"expect":["would_deliver"]},
  {"name":"small invoice","event":{"id":"2","source":"billing.stripe","type":"invoice.paid","schemaversion":"v1","data":{"amount":50}},"expect":["content_filter_mismatch"]},
  {"name":"new schema","event":{"id":"3","source":"billing.stripe","type":"invoice.paid","schemaversion":"v2","data":{"amount":150}},"expect":["schema_version_mismatch"]}
]`)

	code, stdout, stderr := runCLI(t, "event", "test", "--fixtures", "events.json")
	if code != 0 || stderr != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	for _, want := range []string{`PASS "large invoice" subscription #1 (billing.* / invoice.paid)`, "would_deliver", "content_filter_mismatch", "schema_version_mismatch", "3 fixtures, 3 checks, 0 failed"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("missing %q in %q", want, stdout)
		}
	}

	writeEventTestFile(t, filepath.Join(dir, "gregale.yaml"), strings.Replace(manifest, `"$gt":100`, `"$gt":200`, 1))
	code, stdout, stderr = runCLI(t, "event", "test", "--fixtures", "events.json", "--json")
	if code != 1 || stderr != "" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var report struct {
		Passed   bool
		Fixtures []struct {
			Name   string
			Checks []struct {
				Subscription int
				Source       string
				Type         string
				Expected     string
				Actual       string
				Passed       bool
			}
		}
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	if report.Passed || len(report.Fixtures) != 3 {
		t.Fatalf("unexpected report: %s", stdout)
	}
	for i, wantPassed := range []bool{false, true, true} {
		checks := report.Fixtures[i].Checks
		if len(checks) != 1 || checks[0].Passed != wantPassed {
			t.Fatalf("unexpected fixture result: %+v", report.Fixtures[i])
		}
	}
	fixture := report.Fixtures[0]
	check := fixture.Checks[0]
	if fixture.Name != "large invoice" || check.Subscription != 1 || check.Source != "billing.*" || check.Type != "invoice.paid" ||
		check.Expected != "would_deliver" || check.Actual != "content_filter_mismatch" {
		t.Fatalf("regression diagnostic: %+v", fixture)
	}
}

func TestCmdEventsTestExplicitManifestUsesDeclarationOrder(t *testing.T) {
	dir := eventTestDirectory(t)
	writeEventTestFile(t, filepath.Join(dir, "proposed.toml"), `[[triggers.event]]
source = "billing.*"
type = "invoice.paid"
[[triggers.event]]
source = "billing.*"
type = "invoice.voided"
`)
	writeEventTestFile(t, filepath.Join(dir, "events.json"), `[
  {"name":"invoice paid","event":{"id":"1","source":"billing.stripe","type":"invoice.paid","data":{}},"expect":["would_deliver","pattern_mismatch"]}
]`)
	code, stdout, stderr := runCLI(t, "event", "test", "--manifest", "proposed.toml", "--fixtures", "events.json")
	if code != 0 || !strings.Contains(stdout, "subscription #2 (billing.* / invoice.voided): expected pattern_mismatch, got pattern_mismatch") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestCmdEventsTestRejectsInvalidFixtures(t *testing.T) {
	dir := eventTestDirectory(t)
	writeEventTestFile(t, filepath.Join(dir, "gregale.yaml"), "event_triggers:\n  - source: billing.*\n    type: invoice.paid\n")
	for _, tc := range []struct{ name, fixture, want string }{
		{"empty suite", `[]`, "expected at least one fixture"},
		{"missing expectation", `[{"name":"invoice","event":{"id":"1","source":"billing.stripe","type":"invoice.paid","data":{}},"expect":[]}]`, `fixture "invoice" requires one expectation per subscription`},
		{"misspelled field", `[{"name":"invoice","event":{"id":"1","source":"billing.stripe","type":"invoice.paid","schema_version":"v1","data":{}},"expect":["would_deliver"]}]`, `unknown field "schema_version"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeEventTestFile(t, filepath.Join(dir, "events.json"), tc.fixture)
			code, stderr := main.RunWithStderr(t, func() int {
				return main.Run([]string{"event", "test", "--fixtures", "events.json"})
			})
			if code != 1 || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit=%d stderr=%q, want %q", code, stderr, tc.want)
			}
		})
	}
}

func eventTestDirectory(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_JSON", "0")
	t.Setenv("FAAS_API", "http://offline.invalid")
	return dir
}

func writeEventTestFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}
