package releasediff

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261021101117 — what a release changed, by key, never by value.

var t0 = time.Date(2026, 10, 21, 9, 0, 0, 0, time.UTC)

func release(id string, at time.Time, edit func(*state.Deployment)) state.Deployment {
	d := state.Deployment{ID: id, AppID: "app", Scope: api.DefaultEnvScope, Status: state.DeploySuperseded, CreatedAt: at,
		CommitSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SourceURL: "https://github.com/acme/shop.git", ImageDigest: "sha256:a",
		Handler: "index.handler", ReleaseCommand: []string{"node", "migrate.mjs"}}
	if edit != nil {
		edit(&d)
	}
	return d
}

func TestPredecessorIsTheLastReleaseThatServed(t *testing.T) {
	to := release("to", t0.Add(4*time.Hour), func(d *state.Deployment) { d.Status = state.DeployLive })
	rows := []state.Deployment{
		release("old", t0, nil),
		release("served", t0.Add(time.Hour), nil),
		release("same-time", t0.Add(time.Hour), nil),
		release("failed", t0.Add(2*time.Hour), func(d *state.Deployment) { d.Status = state.DeployFailed }),
		release("parked", t0.Add(3*time.Hour), func(d *state.Deployment) {
			d.Status, d.TrafficPercentExplicit = state.DeployLive, true
			completed := t0.Add(3 * time.Hour)
			d.RolloutCompletedAt = &completed
		}),
		release("staging", t0.Add(3*time.Hour), func(d *state.Deployment) { d.Scope = "staging" }),
		release("newer", t0.Add(5*time.Hour), nil),
		to,
	}
	got, ok := state.InferReleaseDiffPredecessor(rows, to)
	if !ok || got.ID != "served" {
		t.Fatalf("predecessor = %q, %v; want served", got.ID, ok)
	}
	if _, ok := state.InferReleaseDiffPredecessor([]state.Deployment{to}, to); ok {
		t.Fatal("a first release has no predecessor")
	}
	rows = append(rows, release("demoted", t0.Add(3*time.Hour+time.Minute), func(d *state.Deployment) {
		d.Status, d.TrafficPercentExplicit = state.DeployLive, true
		ended := to.CreatedAt
		d.ServingEndedAt = &ended
	}))
	if got, ok := state.InferReleaseDiffPredecessor(rows, to); !ok || got.ID != "demoted" {
		t.Fatalf("predecessor = %q, %v; want demoted", got.ID, ok)
	}
}

func TestCompareReportsEachSection(t *testing.T) {
	from := release("from", t0, func(d *state.Deployment) {
		d.Revision = 41
		d.OverrideEnv = json.RawMessage(`{"A":"1","B":"2"}`)
		d.Sidecars = json.RawMessage(`[{"name":"proxy"}]`)
	})
	to := release("to", t0.Add(time.Hour), func(d *state.Deployment) {
		d.Revision, d.CommitSHA, d.ImageDigest, d.Handler = 42, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "sha256:b", "main.handler"
		d.ReleaseCommand = []string{"node", "migrate.mjs", "--to", "7"}
		d.OverrideEnv = json.RawMessage(`{"A":"9","C":"3"}`)
		d.Sidecars = json.RawMessage(` [ { "name" : "proxy" } ] `)
	})
	fromCfg := &state.ConfigRevision{Revision: 3, Variables: map[string]string{"KEEP": "1", "GONE": "x", "EDIT": "a"},
		Secrets: map[string]state.ConfigSecretFingerprint{"TOKEN": {Version: 1}, "OLD": {Version: 1}}}
	toCfg := &state.ConfigRevision{Revision: 5, Variables: map[string]string{"KEEP": "1", "EDIT": "b", "NEW": "y"},
		Secrets: map[string]state.ConfigSecretFingerprint{"TOKEN": {Version: 2}}}
	d := Compare(Inputs{App: state.App{Slug: "shop"}, From: &from, To: to, FromConfig: fromCfg, ToConfig: toCfg, PkgsKnown: true,
		FromPkgs: []Package{{"pkg:npm/express", "4.18.0"}, {"pkg:npm/left-pad", "1.0.0"}},
		ToPkgs:   []Package{{"pkg:npm/express", "4.19.2"}, {"pkg:npm/zod", "3.23.0"}}})

	if d.From == nil || d.From.Revision != 41 || d.To.Revision != 42 {
		t.Fatalf("sides = %+v → %+v", d.From, d.To)
	}
	if !d.Code.Changed || !d.Code.ImageChanged ||
		d.Code.CompareURL != "https://github.com/acme/shop/compare/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa...bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("code = %+v", d.Code)
	}
	wantVars := []api.ReleaseDiffKey{{Key: "EDIT", Change: "changed"}, {Key: "GONE", Change: "removed"}, {Key: "NEW", Change: "added"}}
	wantSecrets := []api.ReleaseDiffKey{{Key: "OLD", Change: "removed"}, {Key: "TOKEN", Change: "changed"}}
	if !d.Config.Known || !reflect.DeepEqual(d.Config.Variables, wantVars) || !reflect.DeepEqual(d.Config.Secrets, wantSecrets) {
		t.Fatalf("config = %+v", d.Config)
	}
	encoded, _ := json.Marshal(d)
	for _, value := range []string{`"a"`, `"b"`, `"y"`, `"9"`} {
		if strings.Contains(string(encoded), value) {
			t.Fatalf("diff leaked the value %s: %s", value, encoded)
		}
	}
	deps := d.Dependencies
	if !deps.Known || len(deps.Added) != 1 || deps.Added[0].Name != "pkg:npm/zod" || len(deps.Removed) != 1 ||
		len(deps.Changed) != 1 || deps.Changed[0].From != "4.18.0" || deps.Changed[0].To != "4.19.2" {
		t.Fatalf("dependencies = %+v", deps)
	}
	fields := map[string]api.ReleaseDiffField{}
	for _, f := range d.Runtime {
		fields[f.Field] = f
	}
	if fields["handler"].To != "main.handler" || fields["env_override_keys"].From != "A,B" || fields["env_override_keys"].To != "A,C" {
		t.Fatalf("runtime = %+v", d.Runtime)
	}
	if _, ok := fields["sidecars"]; ok {
		t.Fatalf("reformatted JSON must not count as a change: %+v", d.Runtime)
	}
	if !d.Database.Changed || d.Database.ToReleaseCommand != "node migrate.mjs --to 7" {
		t.Fatalf("database = %+v", d.Database)
	}
	if d.Summary != "new code, 5 config keys, 3 packages, 2 runtime settings, release command changed (database binding coverage unknown)" {
		t.Fatalf("summary = %q", d.Summary)
	}
}

func TestCompareCommandArgumentsAndExecutionMode(t *testing.T) {
	from := release("from", t0, func(d *state.Deployment) {
		d.ReleaseCommand = []string{"bin/migrate", "--label", "phase one"}
		d.OverrideEntrypoint = []string{"bin/server", "phase one"}
		d.OverrideCmd = []string{"--label", "phase one"}
	})
	to := release("to", t0.Add(time.Hour), func(d *state.Deployment) {
		d.ReleaseCommand = []string{"bin/migrate", "--label", "phase", "one"}
		d.OverrideEntrypoint = []string{"bin/server", "phase", "one"}
		d.OverrideCmd = []string{"--label", "phase", "one"}
	})
	d := Compare(Inputs{From: &from, To: to})
	if !d.Database.Changed || d.Database.FromReleaseCommand != `bin/migrate --label "phase one"` ||
		d.Database.ToReleaseCommand != "bin/migrate --label phase one" {
		t.Fatalf("release argument boundaries = %+v", d.Database)
	}
	want := []api.ReleaseDiffField{
		{Field: "entrypoint", From: `bin/server "phase one"`, To: "bin/server phase one"},
		{Field: "command", From: `--label "phase one"`, To: "--label phase one"},
	}
	if !reflect.DeepEqual(d.Runtime, want) {
		t.Fatalf("runtime argument boundaries = %+v, want %+v", d.Runtime, want)
	}

	from.ReleaseCommand, to.ReleaseCommand = []string{"bin/migrate"}, []string{"bin/migrate"}
	to.ReleaseCommandShell = true
	d = Compare(Inputs{From: &from, To: to})
	if !d.Database.Changed || d.Database.FromReleaseCommand != "bin/migrate" ||
		d.Database.ToReleaseCommand != `(shell) "bin/migrate"` {
		t.Fatalf("release shell mode = %+v", d.Database)
	}
}

func TestCompareStartupConfigurationReportsOriginsWithoutTokens(t *testing.T) {
	from, to := release("from", t0, nil), release("to", t0.Add(time.Hour), nil)
	startup := func(origin api.ReleaseDiffConfigOrigin, version string) *state.DeploymentRuntimeConfig {
		return &state.DeploymentRuntimeConfig{
			Variables: map[string]state.DeploymentRuntimeConfigEntry{"PORT": {Origin: origin, Fingerprint: "same-input-token"}},
			Secrets:   map[string]state.DeploymentRuntimeConfigEntry{"TOKEN": {Origin: api.ReleaseDiffAppConfig, Fingerprint: version}},
		}
	}
	evidence := &api.ReleaseDiffConfigEvidence{Source: api.ReleaseDiffConfigRecorded, Scope: "default"}
	diff := Compare(Inputs{From: &from, To: to, FromConfigEvidence: evidence, ToConfigEvidence: evidence,
		FromRuntimeConfig: startup(api.ReleaseDiffProjectEnvironmentConfig, "internal-version-one"),
		ToRuntimeConfig:   startup(api.ReleaseDiffAppConfig, "internal-version-two")})
	want := api.ReleaseDiffKey{Key: "PORT", Change: api.ReleaseDiffChanged,
		FromOrigin: api.ReleaseDiffProjectEnvironmentConfig, ToOrigin: api.ReleaseDiffAppConfig}
	if !diff.Config.Known || diff.Config.ToEvidence.Source != api.ReleaseDiffConfigRecorded ||
		!reflect.DeepEqual(diff.Config.Variables, []api.ReleaseDiffKey{want}) ||
		len(diff.Config.Secrets) != 1 || diff.Config.Secrets[0].Change != api.ReleaseDiffChanged {
		t.Fatalf("startup configuration diff = %+v", diff.Config)
	}
	raw, err := json.Marshal(diff.Config)
	if err != nil || strings.Contains(string(raw), "internal-version") || strings.Contains(string(raw), "same-input-token") {
		t.Fatalf("startup configuration diff contains internal comparison tokens: %s, %v", raw, err)
	}
}

func TestCompareUnknownSectionsAndFirstRelease(t *testing.T) {
	from, to := release("from", t0, nil), release("to", t0.Add(time.Hour), nil)
	d := Compare(Inputs{App: state.App{Slug: "shop"}, From: &from, To: to, ConfigNote: "history pruned", PkgsNote: "image releases have no build SBOM"})
	if d.Config.Known || d.Config.Note != "history pruned" || d.Dependencies.Known || d.Dependencies.Note != "image releases have no build SBOM" ||
		d.Code.Changed || d.Summary != "no changes found in available evidence (configuration, packages and database binding coverage unknown)" {
		t.Fatalf("diff = %+v", d)
	}
	first := Compare(Inputs{App: state.App{Slug: "shop"}, To: to})
	if first.From != nil || first.Summary != "first release" || !first.Code.Changed {
		t.Fatalf("first = %+v", first)
	}
}

func TestConfigAtPicksTheRevisionInForce(t *testing.T) {
	revs := []state.ConfigRevision{{Revision: 7, CreatedAt: t0.Add(2 * time.Hour)}, {Revision: 5, CreatedAt: t0}, {Revision: 6, CreatedAt: t0.Add(time.Hour)}}
	if r, ok := ConfigAt(revs, t0.Add(90*time.Minute)); !ok || r.Revision != 6 {
		t.Fatalf("at 1h30 = %+v, %v", r, ok)
	}
	if _, ok := ConfigAt(revs, t0.Add(-time.Minute)); ok {
		t.Fatal("no revision is older than the release")
	}
}

func TestSummarySurfacesWeakenedAuthentication(t *testing.T) {
	for _, kind := range []string{"anonymous_access_added", "security_requirements_weakened"} {
		t.Run(kind, func(t *testing.T) {
			report := api.ReleaseDiff{
				Config: api.ReleaseDiffConfig{Known: true}, Dependencies: api.ReleaseDiffDependencies{Known: true},
				APIContract: &api.ReleaseDiffAPIContract{
					Status: api.ReleaseDiffContractPartial, UnknownCount: 2,
					Unknowns: []api.ReleaseDiffContractFinding{{Kind: "response_comparison_incomplete"}, {Kind: kind}},
				},
			}
			if got := Summary(report); got != "weakened authentication requires review (API contract coverage unknown)" {
				t.Fatalf("summary omitted the confirmed authentication change: %q", got)
			}
		})
	}
}

func TestCompareURLOnlyForTheSameGitHubRepository(t *testing.T) {
	a, b := "1111111", "2222222"
	for _, tc := range []struct {
		from, to, want string
	}{
		{"https://github.com/acme/shop", "https://github.com/acme/shop.git", "https://github.com/acme/shop/compare/1111111...2222222"},
		{"https://codeload.github.com/acme/shop/tar.gz/1111111", "github://Acme/shop@2222222", "https://github.com/Acme/shop/compare/1111111...2222222"},
		{"https://codeload.github.com/acme/shop/tar.gz/main", "github://acme/shop@2222222", ""},
		{"github://acme/shop@2222222", "github://acme/shop@2222222", ""},
		{"https://github.com/acme/shop", "https://github.com/acme/other", ""},
		{"https://gitlab.com/acme/shop", "https://gitlab.com/acme/shop", ""},
		{"http://github.com/acme/shop", "http://github.com/acme/shop", ""},
	} {
		if got := CompareURL(tc.from, tc.to, a, b); got != tc.want {
			t.Fatalf("CompareURL(%q, %q) = %q, want %q", tc.from, tc.to, got, tc.want)
		}
	}
	if CompareURL("https://github.com/acme/shop", "https://github.com/acme/shop", "main", b) != "" {
		t.Fatal("a non-SHA ref must not be linked")
	}
}

func TestParseSBOMAndPackageLimits(t *testing.T) {
	sbom := `{"bomFormat":"CycloneDX","components":[
		{"name":"express","version":"4.19.2","purl":"pkg:npm/express@4.19.2"},
		{"group":"org.slf4j","name":"slf4j-api","version":"2.0.9"},
		{"name":"scoped","version":"1.0.0","purl":"pkg:npm/%40acme/scoped@1.0.0?vcs=x"}]}`
	pkgs, err := ParseSBOM(strings.NewReader(sbom), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	want := []Package{{"pkg:npm/express", "4.19.2"}, {"org.slf4j/slf4j-api", "2.0.9"}, {"pkg:npm/%40acme/scoped", "1.0.0"}}
	if !reflect.DeepEqual(pkgs, want) {
		t.Fatalf("packages = %+v", pkgs)
	}
	if _, err := ParseSBOM(strings.NewReader(sbom), 10); !errors.Is(err, ErrSBOMTooLarge) {
		t.Fatalf("oversized SBOM err = %v", err)
	}
	var many []Package
	for i := 0; i < 5; i++ {
		many = append(many, Package{Name: "pkg:npm/p" + string(rune('a'+i)), Version: "1"})
	}
	added, _, _, truncated := PackageChanges(nil, many, 3)
	if len(added) != 3 || !truncated || added[0].Name != "pkg:npm/pa" {
		t.Fatalf("added = %+v, truncated = %v", added, truncated)
	}
}

// A failed build has no runtime base yet; the diff read "runtime_base: node24
// → empty" and counted a runtime setting nobody changed (CLI journey
// 2026-11-05, #6638). Missing build evidence is unknown, not a change.
func TestCompareRuntimeBaseWithoutBuildEvidence(t *testing.T) {
	built := func(id string, rev int, base string) state.Deployment {
		return release(id, t0.Add(time.Duration(rev)*time.Hour), func(d *state.Deployment) {
			d.Revision, d.RuntimeBase, d.RootfsPath = rev, base, "/var/lib/faas/layers/"+id+".ext4"
		})
	}
	unbuilt := func(id string, rev int) state.Deployment {
		return release(id, t0.Add(time.Duration(rev)*time.Hour), func(d *state.Deployment) {
			d.Revision, d.RuntimeBase, d.RootfsPath, d.ImageDigest = rev, "", "", ""
		})
	}
	image := release("img", t0.Add(5*time.Hour), func(d *state.Deployment) {
		d.Revision, d.RuntimeBase, d.ImageDigest = 5, "", "sha256:abc"
	})
	for _, tc := range []struct {
		name         string
		from, to     state.Deployment
		wantChange   bool
		wantUnknown  string
		wantNoChange bool
	}{
		{name: "successful to successful, same base", from: built("a", 1, "node24"), to: built("b", 2, "node24"), wantNoChange: true},
		{name: "successful to failed", from: built("a", 1, "node24"), to: unbuilt("b", 2), wantUnknown: "runtime base unknown: v2 made no build artifact"},
		{name: "successful to in progress", from: built("a", 1, "node24"), to: unbuilt("c", 3), wantUnknown: "v3 made no build artifact"},
		{name: "failed to successful", from: unbuilt("b", 2), to: built("d", 4, "node24"), wantUnknown: "v2 made no build artifact"},
		{name: "genuinely changed base", from: built("a", 1, "node22"), to: built("d", 4, "node24"), wantChange: true},
		{name: "source build to image", from: built("a", 1, "node24"), to: image, wantChange: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			from := tc.from
			bindings := state.ReleasePostgresBindings{}
			config := &state.DeploymentRuntimeConfig{Postgres: bindings}
			d := Compare(Inputs{App: state.App{Slug: "shop"}, From: &from, To: tc.to, FromRuntimeConfig: config, ToRuntimeConfig: config,
				FromMigration: bindings, ToMigration: bindings, PkgsKnown: true})
			changed := false
			for _, f := range d.Runtime {
				changed = changed || f.Field == "runtime_base"
			}
			if changed != tc.wantChange {
				t.Fatalf("runtime_base in Runtime = %t, want %t: %+v", changed, tc.wantChange, d.Runtime)
			}
			if tc.wantUnknown != "" && !strings.Contains(d.Summary, tc.wantUnknown) {
				t.Fatalf("summary = %q, want %q", d.Summary, tc.wantUnknown)
			}
			if tc.wantUnknown == "" && strings.Contains(d.Summary, "unknown") {
				t.Fatalf("summary = %q reports unknown evidence", d.Summary)
			}
			if tc.wantUnknown != "" && strings.Contains(d.Summary, "runtime setting") {
				t.Fatalf("summary counted unknown evidence as a change: %q", d.Summary)
			}
			if tc.wantNoChange && d.Summary != "no changes found" {
				t.Fatalf("summary = %q", d.Summary)
			}
		})
	}
}
