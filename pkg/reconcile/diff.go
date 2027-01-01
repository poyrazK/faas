// Diff between a fresh reposcan.Result and the project's existing
// membership. The merge key is reposcan.Workload.Key() =
// (RootDir, Name). Two members with the same key collapse into
// one Action — there is no per-source fan-out.
//
// Copying the priority list from cmd/apid/scan_service.go:474-491
// was the only way to produce a state.ProjectScanSource from a
// reposcan.Result without importing cmd/apid (a cyclic dep —
// pkg/reconcile must stay vendorable by cmd/githubd). The two
// copies diverge only if the detector fan-out in pkg/reposcan
// changes; the unit test TestReconcile_DeriveScanSource_MirrorsApid
// pins the priority list verbatim so the divergence shows up at
// PR-review time.

package reconcile

import (
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/capgrant"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// Action is the canonical reconcile primitive. Created by
// workloadDiff, consumed by applyActions. Fields:
//
//   - Op: "create" | "update" | "remove"
//   - Workload: the reposcan-side input (zero on remove)
//   - App: the state-side row (zero on create)
//   - StartCommand: the resolved start_command override (empty on
//     remove). Pre-resolved here so apply.go never has to inspect
//     Workload.Command.
//
// fieldsChanged is populated by applyActions on a successful
// update so the audit row can carry the structured diff.
type Action struct {
	Op            string
	Workload      reposcan.Workload
	App           state.App
	StartCommand  string
	fieldsChanged []string
}

// workloadDiff produces the create/update/remove set for a
// reconcile. existing is the result of store.AppsForProject —
// already filtered to status <> 'deleted' by the store layer
// (store.go:608-612). exclude is the operator --exclude set,
// keyed by lowercased WorkloadName; any existing app whose
// lowercased WorkloadName is in exclude is DROPPED before the
// removes loop, so the diff never emits a remove Action for an
// operator-excluded app. Code-review finding #1 (PR #1065): the
// earlier version didn't honor exclude, so `--exclude=foo` for an
// existing app silently soft-deleted the app via workloadDiff's
// removes loop + applyActions.applyRemove → SoftDeleteAppCascade.
// The order of the returned slice is stable: creates first
// (sorted by workload.Name), then updates (sorted by
// app.WorkloadName), then removes (sorted by app.WorkloadName).
// Stable ordering is testable and, more importantly, makes the
// audit log deterministic across retries.
//
// The diff is INTENTIONALLY conservative: a (RootDir, WorkloadName)
// present in both scan and existing but with identical columns is
// NOT emitted as an update. The update path only fires when at
// least one of RootDir / WorkloadName / WorkloadClass /
// StartCommand actually changed. This keeps the audit log clean and
// avoids spurious project.workload.changed rows on every scan.
func workloadDiff(
	scan reposcan.Result,
	project state.Project,
	existing []state.App,
	exclude map[string]bool,
) []Action {
	availableServices := availableServiceNames(scan, project, existing)
	// Filter existing apps whose WorkloadName is in exclude.
	// Without this filter, the removes loop below would emit a
	// remove Action for every existing app that the scan
	// (already --exclude-filtered upstream) doesn't carry, and
	// applyActions.applyRemove would SoftDeleteAppCascade the
	// app the operator explicitly asked to leave alone.
	if len(exclude) > 0 {
		filtered := make([]state.App, 0, len(existing))
		excludedNames := make(map[string]bool)
		for _, a := range existing {
			if AppMatchesSelectors(exclude, a) {
				excludedNames[strings.ToLower(a.WorkloadName)] = true
				continue
			}
			filtered = append(filtered, a)
		}
		existing = filtered
		scan.Workloads = slices.DeleteFunc(slices.Clone(scan.Workloads), func(w reposcan.Workload) bool {
			return WorkloadMatchesSelectors(exclude, w) || excludedNames[strings.ToLower(w.Name)]
		})
	}
	// workload_name is the durable project identity. RootDir is mutable build
	// metadata, so moving a service directory must produce one update instead
	// of a destructive remove/create pair.
	existingByName := make(map[string]state.App, len(existing))
	for _, a := range existing {
		existingByName[a.WorkloadName] = a
	}
	// A renamed service updates its previous name's app in place
	// (ADR-20261029090000), so that app is neither removed nor recreated.
	renamed := RenamedWorkloads(scan.Workloads, existing)
	for previous, current := range renamed {
		existingByName[current] = existingByName[previous]
		delete(existingByName, previous)
	}

	// Build the workload-name index of scan workloads.
	scanByName := make(map[string]reposcan.Workload, len(scan.Workloads))
	for _, w := range scan.Workloads {
		scanByName[w.Name] = w
	}

	var creates []Action
	var updates []Action
	var removes []Action

	for _, w := range scan.Workloads {
		a, ok := existingByName[w.Name]
		if !ok {
			creates = append(creates, Action{
				Op:           "create",
				Workload:     w,
				StartCommand: resolveStartCommand(w),
			})
			continue
		}
		w = keepServingClass(w, a)
		desired := startCommandFor(a, w)
		changed := diffFieldsChanged(a, w, desired, availableServices)
		if len(changed) == 0 && JoinedOutsideSource(a) {
			// The first source to name an added app takes it over, which
			// clears the marker even when nothing else changes.
			changed = []string{"source"}
		}
		if len(changed) == 0 {
			// No-op: same key, same columns. Skip.
			continue
		}
		updates = append(updates, Action{
			Op:            "update",
			Workload:      w,
			App:           a,
			StartCommand:  desired,
			fieldsChanged: changed,
		})
	}

	for _, a := range existing {
		if _, ok := scanByName[a.WorkloadName]; ok {
			continue
		}
		if _, ok := renamed[a.WorkloadName]; ok {
			continue
		}
		// A function the repository no longer declares keeps its app; deleting
		// it stays explicit (ADR-20261108160000 §2).
		if a.Type == state.AppTypeFunction || JoinedOutsideSource(a) {
			continue
		}
		removes = append(removes, Action{
			Op:  "remove",
			App: a,
		})
	}

	// Stable ordering. The diff's order is observable in the audit log
	// and drives the sequential project build enqueue path. Prefer a
	// dependency order for creates; fall back to lexical order for a
	// direct caller that bypassed admission validation.
	if order, err := reposcan.DependencyOrder(scan.Workloads, scan.Managed, scan.DependencyReferences); err == nil {
		sortActionsByDependencyOrder(creates, order)
	} else {
		sortActionsByName(creates, true)
	}
	sortActionsByName(updates, false)
	sortActionsByName(removes, false)

	out := make([]Action, 0, len(creates)+len(updates)+len(removes))
	out = append(out, creates...)
	out = append(out, updates...)
	out = append(out, removes...)
	return out
}

// JoinedOutsideSource reports whether the app joined the project through
// `project add-app` or was created with --project, and no deployed source has
// named it since. A deploy whose source does not name it leaves it alone;
// once a source has named it, dropping it from the source removes it
// (ADR-20261219113705 amendment 4).
func JoinedOutsideSource(a state.App) bool {
	return a.Manifest.AddedToProject
}

// PreviewWorkloadUpdates returns the existing apps whose selected workload
// would be changed by production reconciliation. The caller still decides
// whether an unchanged app needs a build (for example a failed deployment).
func PreviewWorkloadUpdates(scan reposcan.Result, project state.Project, existing []state.App, exclude map[string]bool) []state.App {
	var changed []state.App
	for _, action := range workloadDiff(scan, project, existing, exclude) {
		if action.Op == "update" {
			changed = append(changed, action.App)
		}
	}
	return changed
}

func sortActionsByDependencyOrder(as []Action, order []string) {
	position := make(map[string]int, len(order))
	for i, name := range order {
		position[strings.ToLower(name)] = i
	}
	for i := 1; i < len(as); i++ {
		for j := i; j > 0; j-- {
			left, okLeft := position[strings.ToLower(as[j-1].Workload.Name)]
			right, okRight := position[strings.ToLower(as[j].Workload.Name)]
			if !okLeft {
				left = len(order)
			}
			if !okRight {
				right = len(order)
			}
			if left > right {
				as[j-1], as[j] = as[j], as[j-1]
				continue
			}
			break
		}
	}
}

func sortActionsByName(as []Action, byWorkload bool) {
	// Insertion sort: small slices, stable, no extra deps. The
	// worst case is ~100 members (Scale plan cap) so O(n²) is
	// fine.
	for i := 1; i < len(as); i++ {
		for j := i; j > 0; j-- {
			var lhs, rhs string
			if byWorkload {
				lhs = as[j-1].Workload.Name
				rhs = as[j].Workload.Name
			} else {
				lhs = as[j-1].App.WorkloadName
				rhs = as[j].App.WorkloadName
			}
			if strings.ToLower(lhs) > strings.ToLower(rhs) {
				as[j-1], as[j] = as[j], as[j-1]
				continue
			}
			break
		}
	}
}

// resolveStartCommand flattens the workload's Command[] into the
// single string the apps.start_command column stores. Empty
// command → empty string. PR-E's UpdateAppParams treats empty
// string as NULL for the nullable column, so callers don't have
// to think about the NULL vs "" distinction.
func resolveStartCommand(w reposcan.Workload) string {
	if len(w.Command) == 0 {
		return ""
	}
	// Spec §11: a command that contains a secret value (in
	// practice: never; start_command is a process-spec, not a
	// value) must NEVER be logged. We log the length, not the
	// content, in the audit row.
	if w.CommandShell {
		return w.Command[0]
	}
	quoted := make([]string, len(w.Command))
	for i, arg := range w.Command {
		quoted[i] = quoteShellArg(arg)
	}
	return strings.Join(quoted, " ")
}

// startCommandFor is the start command app gets from w: the one the app had
// when it joined the project, unless the source declares its own. A prebuilt
// image brings its own command.
func startCommandFor(app state.App, w reposcan.Workload) string {
	if owner := app.Manifest.OwnerStartCommand; owner != "" && w.Image == "" && (len(w.Command) == 0 || w.CommandInferred) {
		return owner
	}
	return resolveStartCommand(w)
}

func quoteShellArg(arg string) string {
	if arg != "" && strings.IndexFunc(arg, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') &&
			(r < '0' || r > '9') && !strings.ContainsRune("_@%+=:,./-", r)
	}) == -1 {
		return arg
	}
	return "'" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'"
}

// diffFieldsChanged returns the subset of {"root_dir", "workload_name",
// "workload_class", "start_command", "source", "dockerfile", "service_env",
// "service_bindings", "service_binding_policy"} that actually changed
// between the existing state.App and the new scan-derived workload. The columns
// RootDir and WorkloadName are NOT NULL DEFAULT ” in the schema
// so equality is on the empty-string vs populated distinction —
// no NULL handling needed.
func diffFieldsChanged(a state.App, w reposcan.Workload, startCmd string, available ...map[string]struct{}) []string {
	var changed []string
	if w.PlatformTenantRequired != nil && a.PlatformTenantRequired != *w.PlatformTenantRequired {
		changed = append(changed, "platform_tenant_required")
	}
	if a.RootDir != w.RootDir {
		changed = append(changed, "root_dir")
	}
	if a.WorkloadName != w.Name {
		changed = append(changed, "workload_name")
	}
	if a.WorkloadClass != workloadClassFromScan(w) {
		changed = append(changed, "workload_class")
	}
	// StartCommand is NULL-able; the existing App has "" for the
	// unset case (memstore mirrors pgstore via the NULL → ""
	// mapping in the store's read path). Compare on the string
	// value.
	if a.StartCommand != startCmd {
		changed = append(changed, "start_command")
	}
	if a.Manifest.ProjectSourceSHA256 != w.SourceSHA256 {
		changed = append(changed, "source")
	}
	if a.Manifest.BuildDockerfile != w.Dockerfile {
		changed = append(changed, "dockerfile")
	}
	if a.Manifest.DockerfileBuild.SHA256() != w.DockerfileBuild.SHA256() {
		changed = append(changed, "dockerfile_build")
	}
	if a.Manifest.BuildComposeContext != composeBuildContext(w) {
		changed = append(changed, "build_compose_context")
	}
	if a.Manifest.BuildGoCommand != w.GoCommand {
		changed = append(changed, "go_command")
	}
	imageManifest := state.AppManifest{}
	applyProjectImage(&imageManifest, w)
	if a.Manifest.ProjectImage != imageManifest.ProjectImage {
		changed = append(changed, "image")
	}
	if a.Manifest.ProjectImagePort != imageManifest.ProjectImagePort {
		changed = append(changed, "image_port")
	}
	if !reflect.DeepEqual(a.Manifest.ProjectImageHealthcheck, imageManifest.ProjectImageHealthcheck) {
		changed = append(changed, "image_healthcheck")
	}
	if !reflect.DeepEqual(a.Manifest.ProjectReadinessCheck, imageManifest.ProjectReadinessCheck) {
		changed = append(changed, "readiness_check")
	}
	if !reflect.DeepEqual(a.Manifest.ProjectImageProcess, imageManifest.ProjectImageProcess) {
		changed = append(changed, "image_process")
	}
	if !slices.Equal(a.Manifest.ProjectSecretFiles, imageManifest.ProjectSecretFiles) {
		changed = append(changed, "secret_files")
	}
	if api.ConfigFilesDigest(a.Manifest.ProjectConfigFiles) != w.ConfigDigest() {
		changed = append(changed, "config_files")
	}
	if a.Manifest.ProjectHostname != imageManifest.ProjectHostname {
		changed = append(changed, "hostname")
	}
	if !api.EqualHostEntries(a.Manifest.ProjectExtraHosts, imageManifest.ProjectExtraHosts) {
		changed = append(changed, "extra_hosts")
	}
	if !slices.Equal(a.Manifest.ProjectUlimits, imageManifest.ProjectUlimits) {
		changed = append(changed, "ulimits")
	}
	if !api.EqualContainerOptions(a.Manifest.ProjectContainerOptions, imageManifest.ProjectContainerOptions) {
		changed = append(changed, "container_options")
	}
	if !slices.Equal(a.Manifest.ProjectReleaseCommand, imageManifest.ProjectReleaseCommand) ||
		a.Manifest.ProjectReleaseCommandShell != imageManifest.ProjectReleaseCommandShell {
		changed = append(changed, "release_command")
	}
	changed = append(changed, composeResourcesChanged(a, w)...)
	if !maps.Equal(a.Manifest.ProjectDependencyConditions, w.DependsOnConditions) {
		changed = append(changed, "dependency_conditions")
	}
	if a.Manifest.ExecutionMode == "" && scanExecutionMode(w) != "" {
		changed = append(changed, "image_execution_mode")
	}
	var serviceNames map[string]struct{}
	if len(available) > 0 {
		serviceNames = available[0]
	}
	transport := serviceBindingTransportForExistingWorkload(w, a.Manifest.ServiceBindingTransport)
	if !serviceEnvEqual(a.Manifest.Env, serviceEnvForWorkloadWithTransport(nil, w, serviceNames, transport)) {
		changed = append(changed, "service_env")
	}
	if !serviceBindingsEqual(a.Manifest.ServiceBindings, serviceBindingsForWorkloadWithAvailable(w, serviceNames)) {
		changed = append(changed, "service_bindings")
	}
	if !maps.Equal(a.Manifest.ServiceReliability, serviceReliabilityForWorkload(w, serviceNames, a.Manifest.ServiceReliability)) {
		changed = append(changed, "service_reliability")
	}
	if a.Manifest.EffectiveServiceBindingPolicy() != serviceBindingPolicyForExistingWorkload(w, a.Manifest.ServiceBindingPolicy).Effective() {
		changed = append(changed, "service_binding_policy")
	}
	if a.Manifest.EffectiveServiceBindingTransport() != transport.Effective() {
		changed = append(changed, "service_binding_transport")
	}
	if a.Manifest.EffectivePreviewServiceCallsPolicy() != previewServiceCallsPolicyForWorkload(w) {
		changed = append(changed, "preview_service_calls_policy")
	}
	if !allowedServiceCallersEqual(a.Manifest.AllowedServiceCallers, w.AllowedServiceCallers) {
		changed = append(changed, "allowed_service_callers")
	}
	if !allowedServiceCallScopesEqual(a.Manifest.AllowedServiceCallScopes, w.AllowedServiceCallScopes) {
		changed = append(changed, "allowed_service_call_scopes")
	}
	if internalPortsChanged(a.Manifest.Ports, w.InternalPorts) {
		changed = append(changed, "internal_ports")
	}
	if !capgrant.Equal(a.Manifest.Uses, w.Uses) {
		changed = append(changed, "uses")
	}
	return changed
}

func workloadNameSet(workloads []reposcan.Workload) map[string]struct{} {
	set := make(map[string]struct{}, len(workloads))
	for _, workload := range workloads {
		set[strings.ToLower(strings.TrimSpace(workload.Name))] = struct{}{}
	}
	return set
}

// DeriveScanSource picks the project scan_source from the
// workloads that survived any earlier filter. The priority list
// here is the canonical one — apid's scan_service previously
// duplicated it; PR-GH.2 retires the apid copy and routes through
// this exported function instead.
//
// Marker returns ProjectScanSourceSingle when exactly one workload
// survives and that workload is the root-floor (RootDir == "" +
// Name == "app"). detector tag is "root-floor" in that case, not
// in the priority list, so it falls through to the len(workloads)==1
// branch.
//
// Exported so apid (PR-GH.2) and any future caller can derive the
// project scan_source without importing cmd/apid (which would
// create a cyclic dep through pkg/reconcile).
// composeSourceFilenames is the set of filenames the compose
// detector emits as the source prefix. The detector writes
// `src + ": " + name` (pkg/reposcan/compose.go:148) where src is
// the actual manifest filename, so the priority list (which
// probes the detector-class name "compose") must additionally
// probe each filename. Without this, a repo with one
// docker-compose.yml service falls through to len==1 → "single"
// instead of "compose", and any later re-apply that grows to N
// workloads trips the monotonic-upgrade guard with a downgrade
// to "unknown".
var composeSourceFilenames = []string{
	"docker-compose.yml",
	"docker-compose.yaml",
	"compose.yml",
	"compose.yaml",
}

func DeriveScanSource(workloads []reposcan.Workload) state.ProjectScanSource {
	structured := false
	for _, workload := range workloads {
		if workload.DetectedBy.Detector != "" {
			structured = true
			break
		}
	}
	if !structured {
		// Compatibility for callers constructing the pre-Detection workload
		// shape. Real scanner output always takes the structured path below.
		priority := []string{
			"compose", "procfile", "k8s", "render", "fly",
			"serverless", "app.yaml", "workspaces", "convention",
		}
		for _, want := range priority {
			for _, workload := range workloads {
				if matchDetectorSource(want, workload.Source) {
					if want == "app.yaml" {
						return state.ProjectScanSourceSingle
					}
					if want == "workspaces" {
						return state.ProjectScanSourceWorkspace
					}
					return state.ProjectScanSource(want)
				}
			}
		}
		if len(workloads) == 1 {
			return state.ProjectScanSourceSingle
		}
		return state.ProjectScanSourceUnknown
	}

	// Use the scanner's structured provenance. Source is display text and
	// legitimately varies by filename (Procfile, go.work, k8s/foo.yaml); parsing
	// it made scan_source depend on workload count and filename spelling.
	priority := []struct {
		detector string
		source   state.ProjectScanSource
	}{
		{"compose", state.ProjectScanSourceCompose},
		{"procfile", state.ProjectScanSourceProcfile},
		{"k8s", state.ProjectScanSourceK8s},
		{"render", state.ProjectScanSourceRender},
		{"fly", state.ProjectScanSourceFly},
		{"serverless", state.ProjectScanSourceServerless},
		{"functions", state.ProjectScanSourceFunctions},
	}
	for _, candidate := range priority {
		for _, workload := range workloads {
			if workload.DetectedBy.Detector == candidate.detector {
				return candidate.source
			}
		}
	}

	// Workspace, convention, and root-floor seeds intentionally share the
	// "other" detector. Their confidence tier is the structured discriminator.
	bestTier := reposcan.Tier(0)
	for _, workload := range workloads {
		if workload.Tier > bestTier {
			bestTier = workload.Tier
		}
	}
	switch bestTier {
	case reposcan.TierWorkspace:
		return state.ProjectScanSourceWorkspace
	case reposcan.TierConvention:
		return state.ProjectScanSourceConvention
	case reposcan.TierSingle:
		return state.ProjectScanSourceSingle
	case reposcan.TierCompose:
		// app.yaml has no separate persisted scan-source enum. It is a
		// single-app declaration, so retain the established single label.
		if len(workloads) > 0 {
			return state.ProjectScanSourceSingle
		}
	}
	return state.ProjectScanSourceUnknown
}

// matchDetectorSource returns true if a workload source string
// was emitted by the named detector class. Most detectors write
// `<name>:<space>…` (e.g. "fly: web", "k8s/deployment.yaml: web");
// the compose detector writes the actual manifest filename
// (e.g. "docker-compose.yml: api"). The compose class is
// matched specially against composeSourceFilenames.
func matchDetectorSource(detector, source string) bool {
	if detector == "compose" {
		for _, fn := range composeSourceFilenames {
			if strings.HasPrefix(source, fn+":") {
				return true
			}
		}
		// Fallback: also accept the bare "compose:" prefix in
		// case a future detector variant emits it.
		return strings.HasPrefix(source, "compose:") || strings.HasPrefix(source, "compose.")
	}
	return strings.HasPrefix(source, detector+":") ||
		strings.HasPrefix(source, detector+".")
}

// tierRank is the state-side monotonic-upgrade ranking. Higher
// rank wins; a downgrade is rejected. Mirrors pkg/state.tierRank
// (which is unexported). We don't import the unexported helper
// because pkg/reconcile is a different package; the values come
// from the canonical mapping in pkg/state. The enum is duplicated
// here to keep this file self-contained for the test reviewers.
func tierRank(s state.ProjectScanSource) int {
	switch s {
	case state.ProjectScanSourceCompose:
		return 8
	case state.ProjectScanSourceK8s:
		return 8
	case state.ProjectScanSourceRender:
		return 8
	case state.ProjectScanSourceFly:
		return 8
	case state.ProjectScanSourceServerless, state.ProjectScanSourceFunctions:
		return 8
	case state.ProjectScanSourceProcfile:
		return 6
	case state.ProjectScanSourceWorkspace:
		return 4
	case state.ProjectScanSourceConvention:
		return 2
	case state.ProjectScanSourceSingle:
		return 1
	case state.ProjectScanSourceUnknown:
		return 0
	default:
		return 0
	}
}
