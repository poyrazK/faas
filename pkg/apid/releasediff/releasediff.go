// Package releasediff compares two releases of one app (ADR-20261021101117):
// their code, configuration keys, packages, runtime settings and release
// commands. It holds no state; apid loads the inputs.
package releasediff

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Inputs is everything one comparison reads. From is nil without a single
// available baseline. A nil config revision or package list means unknown.
type Inputs struct {
	App                state.App
	From               *state.Deployment
	To                 state.Deployment
	Baseline           *api.ReleaseDiffBaseline
	Retained           *state.ProjectActivationBaselineSnapshot
	FromConfig         *state.ConfigRevision
	ToConfig           *state.ConfigRevision
	FromRuntimeConfig  *state.DeploymentRuntimeConfig
	ToRuntimeConfig    *state.DeploymentRuntimeConfig
	FromConfigEvidence *api.ReleaseDiffConfigEvidence
	ToConfigEvidence   *api.ReleaseDiffConfigEvidence
	ConfigNote         string
	FromPkgs           []Package
	ToPkgs             []Package
	PkgsKnown          bool
	PkgsNote           string
	FromReleaseRun     *api.ReleaseDiffDatabaseRun
	ToReleaseRun       *api.ReleaseDiffDatabaseRun
	FromMigration      state.ReleasePostgresBindings
	ToMigration        state.ReleasePostgresBindings
	APIContract        *api.ReleaseDiffAPIContract
	RoutePolicy        *api.ReleaseDiffRoutePolicy
	FeatureFlags       *api.ReleaseDiffFeatureFlags
}

// Compare builds the diff.
func Compare(in Inputs) api.ReleaseDiff {
	out := api.ReleaseDiff{App: in.App.Slug, To: side(in.To), Baseline: in.Baseline, Runtime: []api.ReleaseDiffField{}, APIContract: in.APIContract, RoutePolicy: in.RoutePolicy,
		FeatureFlags: in.FeatureFlags,
		Config:       api.ReleaseDiffConfig{Variables: []api.ReleaseDiffKey{}, Secrets: []api.ReleaseDiffKey{}},
		Dependencies: api.ReleaseDiffDependencies{Added: []api.ReleaseDiffPackage{}, Removed: []api.ReleaseDiffPackage{}, Changed: []api.ReleaseDiffPackage{}},
	}
	out.Code.ToCommit = in.To.CommitSHA
	out.Database.ToReleaseCommand = releaseCommandText(in.To)
	out.Database.ToRun = in.ToReleaseRun
	if in.Retained != nil {
		return compareRetained(out, in)
	}
	out.Bindings = ComparePostgresInputs(in.FromRuntimeConfig, in.ToRuntimeConfig, in.FromMigration, in.ToMigration)
	if in.From == nil {
		if in.Baseline.Recorded() {
			cutover := "it took traffic"
			priorCount := len(in.Baseline.ServingBefore)
			if activation := in.Baseline.ProjectActivation; activation != nil {
				cutover = "project activation"
				if activation.PreviousDeploymentID != "" {
					priorCount = 1
				}
			}
			switch priorCount {
			case 0:
				out.Summary = "no release was serving before " + cutover
			case 1:
				out.Summary = "the recorded baseline release is no longer available"
			default:
				out.Summary = "multiple releases were serving before " + cutover
			}
			out.Config.Note, out.Dependencies.Note = out.Summary, out.Summary
			return out
		}
		out.Code.Changed = true
		out.Config.Note = "this is the app's first release"
		out.Dependencies.Note = "this is the app's first release"
		out.Database.Changed = len(in.To.ReleaseCommand) != 0
		out.Summary = "first release"
		return out
	}
	from := side(*in.From)
	out.From = &from
	out.Code = code(*in.From, in.To)
	out.Config = config(in)
	out.Dependencies = dependencies(in)
	out.Runtime = RuntimeChanges(*in.From, in.To)
	out.Database.FromReleaseCommand = releaseCommandText(*in.From)
	out.Database.FromRun = in.FromReleaseRun
	out.Database.Changed = !slices.Equal(in.From.ReleaseCommand, in.To.ReleaseCommand) ||
		in.From.ReleaseCommandShell != in.To.ReleaseCommandShell
	out.Summary = Summary(out)
	if clause := unknownRuntimeClause(*in.From, in.To); clause != "" {
		out.Summary += "; " + clause
	}
	return out
}

// buildEvidenceMissing reports a deployment whose build made no artifact
// yet (failed, cancelled or still running), so it has no recorded runtime
// base. imaged stamps the base with the artifact; an image deploy carries its
// digest instead.
func buildEvidenceMissing(d state.Deployment) bool {
	return d.RuntimeBase == "" && d.RootfsPath == "" && d.ImageDigest == ""
}

// unknownRuntimeClause names a runtime base the diff cannot compare because
// one side has no build evidence. A failed build read as "runtime_base:
// node24 → empty", one runtime setting changed, though nothing was asked to
// change (CLI journey 2026-11-05, #6638). It stays out of Runtime and its
// count; the summary says it is unknown and why.
func unknownRuntimeClause(from, to state.Deployment) string {
	if from.RuntimeBase == to.RuntimeBase {
		return ""
	}
	var missing []string
	for _, d := range []state.Deployment{from, to} {
		if buildEvidenceMissing(d) {
			missing = append(missing, releaseName(d))
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "runtime base unknown: " + strings.Join(missing, " and ") + " made no build artifact"
}

func releaseName(d state.Deployment) string {
	if d.Revision > 0 {
		return "v" + strconv.Itoa(d.Revision)
	}
	return "deployment " + d.ID
}

func side(d state.Deployment) api.ReleaseDiffSide {
	return api.ReleaseDiffSide{DeploymentID: d.ID, Revision: d.Revision, CreatedAt: d.CreatedAt.UTC().Format(time.RFC3339),
		DeployedBy: d.DeployedBy, Reason: d.Reason, Tag: d.Tag, PRNumber: d.PRNumber, Commit: d.CommitSHA}
}

func code(from, to state.Deployment) api.ReleaseDiffCode {
	out := api.ReleaseDiffCode{FromCommit: from.CommitSHA, ToCommit: to.CommitSHA,
		ImageChanged: from.ImageDigest != "" && to.ImageDigest != "" && from.ImageDigest != to.ImageDigest}
	commitChanged := from.CommitSHA != to.CommitSHA && (from.CommitSHA != "" || to.CommitSHA != "")
	sourceChanged := from.SourceSHA256 != "" && to.SourceSHA256 != "" && from.SourceSHA256 != to.SourceSHA256
	out.Changed = commitChanged || sourceChanged || out.ImageChanged
	if commitChanged && from.CommitSHA != "" && to.CommitSHA != "" {
		out.CompareURL = CompareURL(from.SourceURL, to.SourceURL, from.CommitSHA, to.CommitSHA)
	}
	return out
}

var commitSHA = func(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// CompareURL links GitHub's compare page when both releases came from the
// same GitHub repository; otherwise it is empty.
func CompareURL(fromSource, toSource, fromCommit, toCommit string) string {
	repo, ok := CompareRepository(fromSource, toSource, fromCommit, toCommit)
	if !ok {
		return ""
	}
	return "https://github.com/" + repo + "/compare/" + fromCommit + "..." + toCommit
}

// CompareRepository names the one GitHub repository both commits came from.
func CompareRepository(fromSource, toSource, fromCommit, toCommit string) (string, bool) {
	repo := githubRepo(toSource, toCommit)
	return repo, repo != "" && strings.EqualFold(repo, githubRepo(fromSource, fromCommit)) && commitSHA(fromCommit) && commitSHA(toCommit)
}

// githubRepo accepts GitHub provenance and the pinned archive locators used
// by source deployments. Archive locators must name the deployment's commit.
func githubRepo(raw, commit string) string {
	if archive, ok := strings.CutPrefix(raw, "https://codeload.github.com/"); ok {
		if repo, pinned := strings.CutSuffix(archive, "/tar.gz/"+commit); pinned && api.ValidAgentRepository(repo) {
			return repo
		}
		return ""
	}
	if source, ok := strings.CutPrefix(raw, "github://"); ok {
		if repo, pinned := strings.CutSuffix(source, "@"+commit); pinned && api.ValidAgentRepository(repo) {
			return repo
		}
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil {
		return ""
	}
	parts := strings.Split(strings.Trim(strings.TrimSuffix(u.Path, ".git"), "/"), "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	for _, p := range parts[:2] {
		if strings.ContainsAny(p, "?#%") {
			return ""
		}
	}
	return parts[0] + "/" + parts[1]
}

// ConfigAt is the newest revision created at or before t; revisions may be
// in any order. It reports false when none is that old.
func ConfigAt(revisions []state.ConfigRevision, t time.Time) (*state.ConfigRevision, bool) {
	var best *state.ConfigRevision
	for i := range revisions {
		r := &revisions[i]
		if r.CreatedAt.After(t) {
			continue
		}
		if best == nil || r.Revision > best.Revision {
			best = r
		}
	}
	return best, best != nil
}

func config(in Inputs) api.ReleaseDiffConfig {
	out := api.ReleaseDiffConfig{
		FromEvidence: in.FromConfigEvidence, ToEvidence: in.ToConfigEvidence, Note: in.ConfigNote,
		Variables: []api.ReleaseDiffKey{}, Secrets: []api.ReleaseDiffKey{},
	}
	if from, to := in.FromRuntimeConfig, in.ToRuntimeConfig; from != nil && to != nil {
		out.Known = true
		out.Variables = runtimeConfigChanges(from.Variables, to.Variables)
		out.Secrets = runtimeConfigChanges(from.Secrets, to.Secrets)
		return out
	}
	from, to := in.FromConfig, in.ToConfig
	if from == nil || to == nil {
		if out.Note == "" {
			out.Note = "the config history no longer reaches one of these releases"
		}
		return out
	}
	out.Known = true
	out.Variables = keyChanges(from.Variables, to.Variables, func(a, b string) bool { return a == b })
	out.Secrets = keyChanges(from.Secrets, to.Secrets, func(a, b state.ConfigSecretFingerprint) bool { return a == b })
	return out
}

func runtimeConfigChanges(from, to map[string]state.DeploymentRuntimeConfigEntry) []api.ReleaseDiffKey {
	changes := keyChanges(from, to, func(a, b state.DeploymentRuntimeConfigEntry) bool { return a == b })
	for i := range changes {
		key := changes[i].Key
		changes[i].FromOrigin, changes[i].ToOrigin = from[key].Origin, to[key].Origin
	}
	return changes
}

// keyChanges lists keys added, removed or changed, by key; values never
// leave this function.
func keyChanges[V any](from, to map[string]V, same func(a, b V) bool) []api.ReleaseDiffKey {
	out := []api.ReleaseDiffKey{}
	for k, b := range to {
		a, ok := from[k]
		switch {
		case !ok:
			out = append(out, api.ReleaseDiffKey{Key: k, Change: api.ReleaseDiffAdded})
		case !same(a, b):
			out = append(out, api.ReleaseDiffKey{Key: k, Change: api.ReleaseDiffChanged})
		}
	}
	for k := range from {
		if _, ok := to[k]; !ok {
			out = append(out, api.ReleaseDiffKey{Key: k, Change: api.ReleaseDiffRemoved})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func dependencies(in Inputs) api.ReleaseDiffDependencies {
	out := api.ReleaseDiffDependencies{Added: []api.ReleaseDiffPackage{}, Removed: []api.ReleaseDiffPackage{}, Changed: []api.ReleaseDiffPackage{}}
	if !in.PkgsKnown {
		out.Note = in.PkgsNote
		if out.Note == "" {
			out.Note = "one of these builds has no SBOM"
		}
		return out
	}
	out.Known = true
	out.Added, out.Removed, out.Changed, out.Truncated = PackageChanges(in.FromPkgs, in.ToPkgs, api.ReleaseDiffPackagesMax)
	return out
}

// RuntimeChanges lists the runtime settings that differ. Env overrides are
// compared by key only.
func RuntimeChanges(from, to state.Deployment) []api.ReleaseDiffField {
	out := []api.ReleaseDiffField{}
	add := func(field, a, b string) {
		if a != b {
			out = append(out, api.ReleaseDiffField{Field: field, From: a, To: b})
		}
	}
	add("kind", string(from.Kind), string(to.Kind))
	add("handler", from.Handler, to.Handler)
	// A side with no build artifact has no runtime base to compare; Compare
	// reports it as unknown instead (#6638).
	if !buildEvidenceMissing(from) && !buildEvidenceMissing(to) {
		add("runtime_base", from.RuntimeBase, to.RuntimeBase)
	}
	add("port", portText(from.OverridePort), portText(to.OverridePort))
	for _, command := range []struct {
		field    string
		from, to []string
	}{
		{field: "entrypoint", from: from.OverrideEntrypoint, to: to.OverrideEntrypoint},
		{field: "command", from: from.OverrideCmd, to: to.OverrideCmd},
	} {
		if !slices.Equal(command.from, command.to) {
			out = append(out, api.ReleaseDiffField{Field: command.field, From: argvText(command.from), To: argvText(command.to)})
		}
	}
	add("min_instances", strconv.Itoa(from.MinInstances), strconv.Itoa(to.MinInstances))
	for _, f := range []struct {
		field    string
		from, to json.RawMessage
	}{
		{"healthcheck", from.OverrideHealthcheck, to.OverrideHealthcheck},
		{"liveness_probe", from.OverrideLivenessProbe, to.OverrideLivenessProbe},
		{"readiness_probe", from.OverrideReadinessProbe, to.OverrideReadinessProbe},
		{"sidecars", from.Sidecars, to.Sidecars},
		{"workflows", from.Workflows, to.Workflows},
	} {
		if !sameJSON(f.from, f.to) {
			out = append(out, api.ReleaseDiffField{Field: f.field, From: presence(f.from), To: presence(f.to)})
		}
	}
	add("env_override_keys", strings.Join(jsonKeys(from.OverrideEnv), ","), strings.Join(jsonKeys(to.OverrideEnv), ","))
	return out
}

func releaseCommandText(deployment state.Deployment) string {
	if deployment.ReleaseCommandShell && len(deployment.ReleaseCommand) != 0 {
		return "(shell) " + strconv.Quote(deployment.ReleaseCommand[0])
	}
	return argvText(deployment.ReleaseCommand)
}

// Keep argument boundaries visible while preserving the usual display for
// simple commands.
func argvText(argv []string) string {
	args := slices.Clone(argv)
	for i, arg := range args {
		if arg == "" || strings.ContainsAny(arg, "\"'\\()") || strings.IndexFunc(arg, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) >= 0 {
			args[i] = strconv.Quote(arg)
		}
	}
	return strings.Join(args, " ")
}

func portText(p int) string {
	if p == 0 {
		return "default"
	}
	return strconv.Itoa(p)
}

// sameJSON compares two JSON documents ignoring formatting; empty and null
// are the same.
func sameJSON(a, b json.RawMessage) bool {
	norm := func(raw json.RawMessage) string {
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || string(raw) == "null" {
			return ""
		}
		var v any
		if json.Unmarshal(raw, &v) != nil {
			return string(raw)
		}
		encoded, _ := json.Marshal(v)
		return string(encoded)
	}
	return norm(a) == norm(b)
}

func presence(raw json.RawMessage) string {
	if sameJSON(raw, nil) {
		return "none"
	}
	return "set"
}

func jsonKeys(raw json.RawMessage) []string {
	var m map[string]json.RawMessage
	if len(bytes.TrimSpace(raw)) == 0 || json.Unmarshal(raw, &m) != nil {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Summary is the one-line description of a diff.
func Summary(d api.ReleaseDiff) string {
	var parts []string
	if d.Code.Changed {
		parts = append(parts, "new code")
	}
	if n := len(d.Config.Variables) + len(d.Config.Secrets); n > 0 {
		parts = append(parts, plural(n, "config key"))
	}
	if n := len(d.Dependencies.Added) + len(d.Dependencies.Removed) + len(d.Dependencies.Changed); n > 0 {
		label := plural(n, "package")
		if d.Dependencies.Truncated {
			label = "more than " + label
		}
		parts = append(parts, label)
	}
	if n := len(d.Runtime); n > 0 {
		parts = append(parts, plural(n, "runtime setting"))
	}
	if contract := d.APIContract; contract != nil {
		if contract.BreakingCount > 0 {
			parts = append(parts, plural(contract.BreakingCount, "breaking API change"))
		}
		if contract.AdditionCount > 0 {
			parts = append(parts, plural(contract.AdditionCount, "compatible API addition"))
		}
		if slices.ContainsFunc(contract.Unknowns, api.ReleaseDiffContractFinding.AuthenticationWeakened) {
			parts = append(parts, "weakened authentication requires review")
		}
	}
	if policy := d.RoutePolicy; policy != nil && policy.ChangeCount > 0 {
		parts = append(parts, plural(policy.ChangeCount, "gateway policy change"))
	}
	if flags := d.FeatureFlags; flags != nil {
		if flags.ChangeCount > 0 {
			parts = append(parts, plural(flags.ChangeCount, "feature flag change"))
		}
		if flags.EnvironmentSettingsChanged {
			parts = append(parts, "feature flag environment settings changed")
		}
	}
	if d.Bindings != nil {
		changed := 0
		for _, bindings := range []api.ReleaseDiffPostgresBindings{d.Bindings.Runtime, d.Bindings.Migration} {
			for _, item := range bindings.Items {
				switch item.Change {
				case api.ReleaseDiffAdded, api.ReleaseDiffRemoved, api.ReleaseDiffChanged:
					changed++
				}
			}
		}
		if changed > 0 {
			parts = append(parts, plural(changed, "database binding"))
		}
	}
	if d.Database.Changed {
		parts = append(parts, "release command changed")
	}
	if run := d.Database.ToRun; run != nil {
		switch run.Status {
		case api.ReleaseDiffRunFailed:
			parts = append(parts, "release task failed")
		case api.ReleaseDiffRunTimedOut:
			parts = append(parts, "release task timed out")
		}
	}
	var unknown []string
	if !d.Config.Known {
		unknown = append(unknown, "configuration")
	}
	if !d.Dependencies.Known {
		unknown = append(unknown, "packages")
	}
	if d.APIContract != nil && d.APIContract.Status != api.ReleaseDiffContractComplete {
		unknown = append(unknown, "API contract coverage")
	}
	if d.RoutePolicy != nil && d.RoutePolicy.Status != api.ReleaseDiffRoutePolicyComplete {
		unknown = append(unknown, "gateway policy coverage")
	}
	if d.FeatureFlags != nil && d.FeatureFlags.Status != api.ReleaseDiffFeatureFlagsComplete {
		unknown = append(unknown, "feature flag coverage")
	}
	if bindings := d.Bindings; bindings != nil &&
		(!bindings.Runtime.FromKnown || !bindings.Runtime.ToKnown || !bindings.Migration.FromKnown || !bindings.Migration.ToKnown) {
		unknown = append(unknown, "database binding coverage")
	}
	if len(unknown) == 0 && len(parts) == 0 {
		return "no changes found"
	}
	summary := strings.Join(parts, ", ")
	if summary == "" {
		summary = "no changes found in available evidence"
	}
	if n := len(unknown); n > 0 {
		coverage := unknown[n-1]
		if n > 1 {
			coverage = strings.Join(unknown[:n-1], ", ") + " and " + coverage
		}
		summary += " (" + coverage + " unknown)"
	}
	return summary
}

func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
