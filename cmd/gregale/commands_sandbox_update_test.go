package main_test

// adr: 20261224200000 — the CLI's name checks and the credentials beyond the
// simple flags.

import (
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

func TestSandboxExtraCredentials(t *testing.T) {
	const integration = "6f1f7b52-7f0e-4d0b-9a3e-1b2c3d4e5f60"
	file := `[{"env":"GITHUB_TOKEN","secret":{"group":"ci","key":"GH"},"hosts":["api.github.com"],"allow":[{"methods":["GET"],"paths":["/repos/acme/**"]}]}]`
	creds, err := main.SandboxExtraCredentials([]string{"ci/NPM", "ci/OWN@npm.example.com"}, []string{integration + "=ai/TOKEN"}, "-", strings.NewReader(file))
	if err != nil {
		t.Fatal(err)
	}
	if len(creds) != 4 || creds[0].Use != "npm" || creds[0].Secret.Key != "NPM" || len(creds[1].Hosts) != 1 || creds[1].Hosts[0] != "npm.example.com" ||
		creds[2].Use != "model" || creds[2].Integration != integration || creds[2].Secret.Group != "ai" ||
		len(creds[3].Allow) != 1 || creds[3].Allow[0].Paths[0] != "/repos/acme/**" {
		t.Fatalf("creds = %+v", creds)
	}
	for name, tc := range map[string]struct {
		npm, models []string
		file        string
	}{
		"npm without key":   {npm: []string{"ci"}},
		"npm empty host":    {npm: []string{"ci/NPM@"}},
		"model without id":  {models: []string{"=ai/TOKEN"}},
		"model without key": {models: []string{integration}},
		"unknown field":     {file: `[{"envv":"T"}]`},
		"not an array":      {file: `{"env":"T"}`},
	} {
		from := ""
		if tc.file != "" {
			from = "-"
		}
		if _, err := main.SandboxExtraCredentials(tc.npm, tc.models, from, strings.NewReader(tc.file)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSandboxNameProblem(t *testing.T) {
	for name, tc := range map[string]struct {
		name        string
		getOrCreate bool
		count       int
		ok          bool
	}{
		"unnamed":           {count: 3, ok: true},
		"named":             {name: "reviewer", getOrCreate: true, count: 1, ok: true},
		"reuse needs name":  {getOrCreate: true, count: 1},
		"bad name":          {name: "Reviewer_1", count: 1},
		"several":           {name: "reviewer", count: 2, ok: true},
		"reuse several":     {name: "reviewer", getOrCreate: true, count: 2},
		"too long to count": {name: strings.Repeat("a", 62), count: 2},
	} {
		if got := main.SandboxNameProblem(tc.name, tc.getOrCreate, tc.count); (got == "") != tc.ok {
			t.Errorf("%s: problem = %q, want accepted %v", name, got, tc.ok)
		}
	}
}

// adr: 20261227171500 — --paused-retention takes days, durations and plan.
func TestSandboxPausedRetentionFlag(t *testing.T) {
	for raw, want := range map[string]int64{"plan": 0, "1h": 3600, "180d": 180 * 86_400, "36500d": 3_153_600_000} {
		if got, err := main.SandboxPausedRetentionFlag(raw); err != nil || got != want {
			t.Errorf("%s = %d %v, want %d", raw, got, err, want)
		}
	}
	for _, raw := range []string{"59m", "36501d", "0", "-1h", "forever", "30"} {
		if got, err := main.SandboxPausedRetentionFlag(raw); err == nil {
			t.Errorf("%s was accepted as %d", raw, got)
		}
	}
}
