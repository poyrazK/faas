package reposcan

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/capgrant"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/markers"
)

// Tier is the rank of the source that produced a workload. Higher
// wins in the merge rule. The values are non-contiguous (1, 3, 5, 8)
// so a future Phase-N adds a new tier without reordering existing
// ones — the gap between Convention(3) and Workspace(5) is the
// margin Phase 5's reconcile fallback can land in without churning
// prior phase output.
type Tier int

const (
	// TierSingle is the root-floor: the repo IS the app, exactly as
	// Phase 1+ shipped. Held back when any higher tier produces a
	// workload.
	TierSingle Tier = 1
	// TierConvention is the directory convention (services/*/,
	// apps/*/, packages/*/, cmd/*/) where each member carries its
	// own Dockerfile or language marker.
	TierConvention Tier = 3
	// TierWorkspace enumerates workspace-graph members (package.json
	// workspaces, pnpm-workspace.yaml, turbo.json, nx.json, go.work,
	// Cargo [workspace]) that also carry a Dockerfile/marker.
	TierWorkspace Tier = 5
	// TierCompose (and the rest of Tier 1) is the highest confidence:
	// the repo declares its workloads explicitly via compose,
	// Procfile, k8s manifests, render.yaml, fly.toml,
	// serverless.yml, or app.yaml.
	TierCompose Tier = 8
)

// Tier wire names, pinned by the OpenAPI PlanWorkload.tier enum.
//
// These are a SEPARATE vocabulary from the detector names in
// seed.go, even though `compose` appears in both: a tier is the
// confidence class of the scan, a detector is the file that produced
// the seed. They are named here so the collision is explicit — a
// future rename of one must not silently rename the other, and
// goconst cannot suggest sharing a constant across the two
// (issue #742 added the detector vocabulary and surfaced the clash).
const (
	tierNameSingle     = "single"
	tierNameConvention = "convention"
	tierNameWorkspace  = "workspace"
	tierNameCompose    = "compose"
	tierNameUnknown    = "unknown"
)

// String makes Tier printable for confirm tables and warning logs.
func (t Tier) String() string {
	switch t {
	case TierSingle:
		return tierNameSingle
	case TierConvention:
		return tierNameConvention
	case TierWorkspace:
		return tierNameWorkspace
	case TierCompose:
		return tierNameCompose
	default:
		return tierNameUnknown
	}
}

// Class is the workload-class hint produced by static scan. Phase 4
// (characterization boot, ADR-051) is the authoritative observer and
// overrides the hint; disagreements are warning + audit event. The
// schema's CHECK constraint on apps.workload_class is the same five
// canonical values plus unknown (apps/projects accept ” and
// 'http'/'graphql'/'grpc'/'job'/'worker' — unknown is the hint-only
// seventh value that gets normalized before insert).
type Class string

const (
	ClassHTTP    Class = "http"
	ClassGraphQL Class = "graphql"
	ClassGRPC    Class = "grpc"
	ClassJob     Class = "job"
	ClassWorker  Class = "worker"
	ClassServer  Class = "server" // k8s Deployment / fly app (class hint; Phase 4 corrects to http)
	ClassUnknown Class = "unknown"
)

// Workload is one discoverable unit of work. Stable, deterministic
// fields; the confirm table in Phase 3 reads these verbatim.
type Workload struct {
	Name string // service name; deterministic sort key
	// AppSlug is control-plane allocation metadata, never a repository declaration.
	// Name remains the identity used by dependencies, configuration and reconcile.
	AppSlug string `json:"-"`
	// SlugPrefix names a new app <prefix><Name> (Compose
	// x-gregale-slug-prefix, or `deploy --project --prefix`); an existing
	// member keeps its slug. reconcile.AllocateAppSlugs applies it.
	SlugPrefix string `json:"-"`
	// StartupDeadlineS is the time-to-ready the repository asks for
	// (Compose x-gregale-startup-deadline, or healthcheck start_period plus
	// retries × interval); 0 keeps the default. Apply caps it at the plan's
	// maximum.
	StartupDeadlineS int `json:"-"`
	// PublicAuthMode is Compose x-gregale-public-auth (open or bearer); ""
	// keeps the plan default for a new app and the app's setting otherwise.
	PublicAuthMode string `json:"-"`
	RootDir        string // build context relative to repo root; "" = root
	Dockerfile     string // explicit path if declared (relative to RootDir)
	// DockerfileBuild carries a source-built Compose service's build.args
	// and build.target (ADR-20261019142544). Nil builds the final stage with
	// every ARG at its default.
	DockerfileBuild *api.DockerfileBuildOptions
	// GoCommand selects which `cmd/<GoCommand>` main package of the Go module
	// at RootDir a source build compiles, for a module with several commands
	// and none at its root (ADR-20261025134512). Empty builds what Railpack
	// picks by default.
	GoCommand        string
	Image            string                  // prebuilt OCI image when the source declares one
	ImageHealthcheck *api.ComposeHealthcheck // partial Compose healthcheck override, prebuilt or built
	// ReadinessCheck is an HTTP or gRPC check of the serving port that gates
	// readiness, from a Kubernetes readinessProbe or startupProbe
	// (ADR-20261029093621 §3). The deployment runs it as its startup probe.
	ReadinessCheck *api.DeploymentHealthcheck
	// IngressSettings are the proxy annotations of the Kubernetes Ingresses
	// that route to the workload (ADR-20261029093621 §6). They are not
	// applied; the plan compares each with what the account's plan does.
	IngressSettings []IngressSetting
	// ImageProcess carries the Compose entrypoint, user, working_dir and stop
	// contract (ADR-1337). A built service's entrypoint is folded into its
	// Command instead (ADR-20261022160000). Nil inherits the image.
	ImageProcess *api.ComposeProcess
	// SecretFiles are the service's Compose secrets, written to /run/secrets
	// (ADR-20261023090000). They name app secrets, never values.
	SecretFiles []api.SecretFile
	// SecretFileSources maps the app secret of each Compose secret declared
	// with file: to that file, relative to the source root. `gregale deploy`
	// reads them locally and sends the values (ADR-20261213183620); they are
	// not part of the plan.
	SecretFileSources map[string]string
	// ConfigFiles are the service's Compose configs with their content, baked
	// into its app layer (ADR-20261206120000).
	ConfigFiles []api.ConfigFile
	// ConfigFilesSHA256 stands in for ConfigFiles when a workload is rebuilt
	// from a plan, which carries only their digest.
	ConfigFilesSHA256 string
	// Hostname and ExtraHosts are the service's Compose hostname and
	// extra_hosts, which its guest applies (ADR-20261208090000).
	Hostname   string
	ExtraHosts []api.HostEntry
	// Ulimits are the service's Compose ulimits, which its guest sets on the
	// app process (ADR-20261208170000).
	Ulimits []api.Ulimit
	// ContainerOptions are the service's Compose sysctls, capabilities,
	// shm_size and tmpfs, which its guest applies (ADR-20261213183620).
	ContainerOptions *api.ContainerOptions
	// Resources are the service's Compose deploy.replicas and resource
	// limits (ADR-20261023120000); nil declares none.
	Resources *api.ComposeResources
	Command   []string // start-command override (compose `command:`, Procfile rhs)
	// CommandShell distinguishes shell-form strings from exec-form argv. The
	// plan wire keeps Command as an array, while reconciliation uses this bit
	// to preserve argument boundaries when persisting start_command.
	CommandShell bool
	// CommandInferred says Gregale guessed Command from the framework; the
	// source declares none. An app's own start command wins over a guess.
	CommandInferred bool `json:"-"`
	// ReleaseCommand is the app-wide pre-activation command declared by a
	// Procfile. It is attached to exactly one deterministic workload so a
	// multi-process project does not run the same migration more than once.
	ReleaseCommand      []string
	ReleaseCommandShell bool
	// ReleaseService names the Compose service whose command is
	// ReleaseCommand: a service this one waits for with
	// service_completed_successfully, which is not deployed as an app
	// (ADR-20261102192943). Empty for a Procfile release command. Reconcile
	// keeps such a command on the app, so every deploy path runs it.
	ReleaseService string `json:",omitempty"`
	// SourceSHA256 identifies the selected workload subtree. It is internal
	// reconciliation metadata; the signed archive hash still binds the full
	// project request.
	SourceSHA256 string
	// SourceHosts are literals in this workload's source that dial another
	// service by its Compose name (detectSourceHosts).
	SourceHosts []api.PlanSourceHost
	// DependsOn contains service names declared by Compose's depends_on or by
	// .gregale/project.yaml (ADR-20261025093331). The graph orders admission;
	// explicit conditions also gate release.
	DependsOn           []string
	DependsOnConditions map[string]string
	// ServiceBindingPolicy is the caller-side internal-service authorization
	// mode declared by Compose's x-gregale-service-policy extension. Empty is
	// the backwards-compatible account policy.
	ServiceBindingPolicy ServiceBindingPolicy
	// ServiceBindingTransport selects the canonical URL scheme injected for
	// internal service bindings. Empty preserves the established HTTP contract.
	ServiceBindingTransport ServiceBindingTransport
	// Uses are the gregale.yaml `uses:` grants of the service
	// (ADR-20261122191423); nil when the service declares none.
	Uses *capgrant.Uses
	// ServiceReliability is caller-owned timeout and retry policy for declared
	// depends_on targets.
	ServiceReliability map[string]api.ServiceReliabilityPolicy
	// PreviewServiceCallsPolicy controls whether this workload, as a
	// production target, accepts internal calls from preview apps.
	PreviewServiceCallsPolicy PreviewServiceCallsPolicy
	// AppProtocol is the wire protocol a Compose service declares with
	// x-gregale-app-protocol (http1, http2 or grpc); empty keeps the app's
	// (ADR-20261105095300).
	AppProtocol string `json:"app_protocol,omitempty"`
	// AllowedServiceCallers is the target-side service policy. Nil permits
	// legacy same-account callers; a non-nil empty list denies every caller.
	AllowedServiceCallers *[]string
	// AllowedServiceCallScopes optionally narrows callers to per-app HTTP
	// method and path-prefix grants. A non-nil empty map denies all callers.
	AllowedServiceCallScopes *api.ServiceCallerScopes
	// PlatformTenantRequired is an explicit ingress policy declaration.
	// Nil preserves an existing app's policy during reconciliation.
	PlatformTenantRequired *bool
	// Streaming (x-gregale-streaming) and WakeAhead (x-gregale-wake-ahead)
	// are explicit app settings from Compose. Nil keeps an existing app's
	// setting and the platform default for a new one.
	Streaming *bool `json:",omitempty"`
	WakeAhead *bool `json:",omitempty"`
	// Access is who may call the service's public URL, declared in
	// gregale.yaml (project.services.<name>.access) or Compose
	// (x-gregale-access): "public" (anyone) or "key" (a Gregale API key).
	// Empty declares nothing: a new app takes the plan default and an
	// existing one keeps its setting (ADR-20261124090000).
	Access string `json:",omitempty"`
	// RenamedFrom is the service's previous name (Compose
	// x-gregale-renamed-from). A deploy updates that name's app in place
	// instead of removing it and creating a new one (ADR-20261029090000).
	RenamedFrom string
	// Unpublished marks a Compose service without `ports:`, which Docker does
	// not publish, or a service .gregale/project.yaml declares internal. A new
	// app for it is internal (ADR-20261022131852, ADR-20261025093331).
	Unpublished bool
	// Labels are the source's labels for the app reconcile creates: a
	// Kubernetes object's metadata.labels, without gregale.dev/ keys or
	// invalid ones (ADR-20261031100025 §7). Nil declares none.
	Labels map[string]string `json:",omitempty"`
	// InternalPorts are internal-only TCP listeners from compose expose:
	// (ADR-576). Nil means the source declares none, so reconcile keeps the
	// app's existing internal listeners; non-nil replaces them.
	InternalPorts []api.WorkloadPort
	// ListenerUnknown marks a worker whose prebuilt image the scan could not
	// read, so it cannot tell whether the service listens. Reconcile keeps
	// an existing app's serving class for it (ADR-20261029120000
	// amendment 2).
	ListenerUnknown bool

	Class Class // http|graphql|grpc|job|worker|server|unknown
	// composeDefaultWorker marks a Compose service that is a worker only
	// because it publishes no ports. Scan makes it an HTTP service when
	// another service calls it, then clears the mark (ADR-20261029120000).
	composeDefaultWorker bool
	Schedule             string // primary cron expression retained for the existing plan wire
	// Schedules is the complete desired cron set. Schedule remains the first
	// expression for compatibility with clients that predate multi-schedule
	// workloads; callers that reconcile crons must use CronSchedules.
	Schedules []CronSchedule
	Ports     []int
	EnvKeys   []string // KEYS only — never values; spec §11 forbids logging secrets
	Source    string   // "compose.yaml: api" (provenance; shown in confirm)
	Tier      Tier
	// DetectedBy is the explainability trace (issue #742). Source
	// already carries human-readable provenance ("compose.yaml: api");
	// this is the STRUCTURED form a client can branch on without
	// parsing that string. Populated by mergeByKey.
	DetectedBy Detection

	// Function is set when the workload deploys as a function app: one
	// entry of a functions project (ADR-20261108160000).
	Function *FunctionWorkload `json:",omitempty"`
}

// ServiceBindingPolicy is the repository declaration consumed by reconcile.
// It intentionally lives in reposcan rather than pkg/api so repository
// detection remains independent of the public wire DTO package.
type ServiceBindingPolicy string

// ServiceBindingTransport is the repository declaration consumed by
// reconciliation for the canonical service-binding URL scheme.
type ServiceBindingTransport string

const (
	ServiceBindingPolicyAccount  ServiceBindingPolicy    = "account"
	ServiceBindingPolicyDeclared ServiceBindingPolicy    = "declared"
	ServiceBindingPolicyProject  ServiceBindingPolicy    = "project"
	ServiceBindingTransportHTTP  ServiceBindingTransport = "http"
	ServiceBindingTransportHTTPS ServiceBindingTransport = "https"
)

type PreviewServiceCallsPolicy string

const (
	PreviewServiceCallsAllow PreviewServiceCallsPolicy = "allow"
	PreviewServiceCallsDeny  PreviewServiceCallsPolicy = "deny"
)

// CronSchedule is one schedule discovered for a workload. Enabled preserves
// source activation state such as Kubernetes CronJob spec.suspend. Timezone
// is the IANA zone the expression runs in (a CronJob's timeZone); empty is
// UTC, or the zone an operator set on an existing cron.
type CronSchedule struct {
	Expression string
	Enabled    bool
	Timezone   string `json:",omitempty"`
}

// ConfigDigest returns api.ConfigFilesDigest of the workload's configs, or
// the digest a plan carried when the workload was rebuilt from one.
func (w Workload) ConfigDigest() string {
	if len(w.ConfigFiles) > 0 {
		return api.ConfigFilesDigest(w.ConfigFiles)
	}
	return w.ConfigFilesSHA256
}

// CronSchedules returns the complete schedule set and adapts legacy detector
// output that populated only Workload.Schedule.
func (w Workload) CronSchedules() []CronSchedule {
	if len(w.Schedules) > 0 {
		return append([]CronSchedule(nil), w.Schedules...)
	}
	if w.Schedule == "" {
		return nil
	}
	return []CronSchedule{{Expression: w.Schedule, Enabled: true}}
}

// Detection is the structured answer to "why does this workload
// exist?" (issue #742). Before this, the detector that produced a
// seed was used purely as a merge tiebreak (merge.go) and then
// discarded — a user whose repo has a Dockerfile AND a package.json
// AND a docker-compose.yml had to read detector source to find out
// which one won.
//
// Detector/Priority describe the seed that won IDENTITY for this
// workload (name, root dir, tier, source, dockerfile). MergedFrom
// names the other detectors that contributed per-field values under
// the merge rule. Together they explain both halves of the merge:
// who won, and who else was in the room.
type Detection struct {
	// Detector is the closed-vocabulary name of the winning
	// detector (detector.String()).
	Detector string
	// Priority is the winning detector's tiebreak weight
	// (detector.priority()). Surfaced so a client can explain an
	// ordering to the user without hard-coding our precedence
	// table, and so a precedence change is visible on the wire.
	Priority uint8
	// MergedFrom names the OTHER detectors whose seeds collapsed
	// into this workload under the (RootDir, Name) merge key,
	// deduplicated and sorted for determinism. Empty when the
	// workload came from exactly one seed — the common case.
	//
	// This is the field that answers "why did my Procfile `web`
	// not get its own workload?": it merged into the compose
	// `web`, and compose won identity on priority.
	MergedFrom []string
	// Marker is the concrete source marker for the winning detector,
	// such as "compose.yaml" or "Procfile". It deliberately excludes
	// the workload name so clients do not have to parse Source.
	Marker string

	// mergedCandidates is retained inside reposcan to build structured
	// merge decisions. It is not serialized directly; MergedFrom remains
	// the compact public summary on the workload.
	mergedCandidates []detectionCandidate
}

// Key returns the merge key described in impl plan §3: pair
// (RootDir, Name). Two sources landing the same key collapse into
// one Workload via merge.go.
func (w Workload) Key() workloadKey {
	return workloadKey{RootDir: w.RootDir, Name: w.Name}
}

// Managed is a service that the repo declared (compose image:,
// render.yaml's pserviced service, etc) but that the platform will
// not provision. The two-drive FROM-base contract rejects stateful
// services at deploy-accept (ADR-046); we surface them as Managed so
// the customer sees them in the confirm table and reads a learnable
// env hint ("DATABASE_URL") instead of a runtime 422.
type Managed struct {
	Name    string // "db", "cache"
	Kind    string // postgres|redis|mysql|…
	EnvHint string // DATABASE_URL, REDIS_URL, …
	Source  string // "compose.yaml: services.db"
	Image   string // original image reference
	// MemoryMB and EvictionPolicy size a redis service's managed cache:
	// its --maxmemory, else its memory limit, and its --maxmemory-policy
	// (prod hunt 2026-12-05: both were dropped, and every Compose cache got
	// the default size). Zero and empty mean the service sets none.
	MemoryMB       int
	EvictionPolicy string
}

// Result is the deterministic scan output. Sorted by Name ascending
// (case-insensitive). Phase 3's confirm table reads this verbatim,
// and Phase 5's reconcile diffs prior Result against new Result to
// emit create/update/remove actions.
type Result struct {
	Workloads []Workload
	Managed   []Managed
	// DependencyReferences validate source-reviewed services omitted from a
	// partial migration. They are never reconciled or built.
	DependencyReferences []Workload `json:"-"`
	Tier                 Tier       // highest tier that produced any workload
	Warnings             []string
	// DetectionWarnings is the structured skip/merge decision trail used
	// by the scan explainability surface. Warnings remains the legacy
	// human-readable list for compatibility.
	DetectionWarnings []DetectionWarning
}

// Scan walks an fs.FS (the extracted tarball in production,
// fstest.MapFS in tests) and returns a deterministic Result. A
// missing source file is a no-op, not an error. The Tier-4 root
// floor is used only when the root contains a deployable marker;
// an empty or documentation-only archive must not masquerade as an
// application. The only error path is invalid-path escape attempts,
// which fail closed so a malicious tarball can never reach the host.
//
// Detector fan-out order is intentional: tier 1 (compose, Procfile,
// k8s, render, fly, serverless, app.yaml) before tier 2/3 so the
// merge rule can prefer an explicit source on a (RootDir, Name)
// collision.
func Scan(fsys fs.FS) (Result, error) {
	return ScanWithOptions(fsys, ScanOptions{})
}

// KubernetesManifestsCapability is the product capability that releases
// ScanOptions.KubernetesManifests (pkg/productcap/catalog.json).
const KubernetesManifestsCapability = "kubernetes-manifests"

// ScanOptions extends Scan with lookups outside the repository and with
// behaviour a product capability releases per account. The zero value
// scans the repository alone, with the behaviour every account gets.
type ScanOptions struct {
	// ImageListening, when set, tells whether a prebuilt Compose image
	// that a request-serving service depends on listens, so it can deploy
	// as an HTTP service (ADR-20261029120000 amendment 2).
	ImageListening ImageListening
	// KubernetesManifests maps a Kubernetes container's resources,
	// readiness/startup exec probe and process fields onto the workload,
	// and reports the pod-spec fields it does not apply
	// (ADR-20261029093621 §3, the kubernetes-manifests capability).
	KubernetesManifests bool
	// HTTPSTransportUnavailable refuses a service that asks for the https
	// service transport (x-gregale-service-transport: https) where the
	// private-service-https capability is off (ADR-20261029230000). The zero
	// value keeps the transport, so an offline scan is unchanged.
	HTTPSTransportUnavailable bool
	// ResourceLabels carries a Kubernetes Deployment's and CronJob's
	// metadata.labels to its workload (ADR-20261031100025 §7, the
	// resource-labels capability). The zero value drops them, as before.
	ResourceLabels bool
	// Functions reads a functions project (gregale.yaml functions: or
	// functions/<name>/ handlers with config in code) as one function
	// workload per function, and nothing else (ADR-20261108160000, the
	// repository-functions capability). The zero value scans as before.
	Functions bool
	// withoutProjectConfig leaves the project block (or the legacy
	// .gregale/project.yaml) off the workloads, so ExplainProjectSetting can
	// show what detection alone declares.
	withoutProjectConfig bool
}

// ScanWithOptions is Scan with opts. Every caller that scans a project for
// an account must pass the same capability options for it, so a push
// deploy and a reviewed deploy produce the same workloads.
func ScanWithOptions(fsys fs.FS, opts ScanOptions) (Result, error) {
	var (
		seeds             []workloadSeed
		managed           []Managed
		warnings          []string
		detectionWarnings []DetectionWarning
		highestTier       Tier
	)
	if opts.Functions {
		if result, ok, err := scanFunctionsProject(fsys); err != nil || ok {
			return result, err
		}
	}

	// Tier 1 — explicit sources. Each detector is paired with its
	// detector tag so the merge rule can break ties on detector
	// precedence (compose > Procfile > k8s > render > fly >
	// serverless > app.yaml) rather than the free-form source
	// string. The Procfile's class=`http` wins over compose's
	// class=`unknown` because detProcfile.priority() > detCompose
	// .priority() at the same tier.
	results := []struct {
		tag detector
		run func(fs.FS) ([]workloadSeed, []Managed, []string, error)
	}{
		{detCompose, detectCompose},
		{detProcfile, detectProcfile},
		{detK8s, func(fsys fs.FS) ([]workloadSeed, []Managed, []string, error) { return detectK8sWith(fsys, opts) }},
		{detRender, detectRender},
		{detFly, detectFly},
		{detServerless, detectServerless},
		{detAppYaml, detectAppYaml},
	}
	for _, r := range results {
		s, m, w, err := r.run(fsys)
		if err != nil {
			return Result{}, err
		}
		for i := range s {
			s[i].tier = TierCompose
			s[i].det = r.tag
			seeds = append(seeds, s[i])
			if TierCompose > highestTier {
				highestTier = TierCompose
			}
		}
		managed = append(managed, m...)
		warnings = append(warnings, w...)
		for _, warning := range w {
			detectionWarnings = append(detectionWarnings, detectionWarningFromString(r.tag, warning))
		}
	}

	// Tier 2 — workspaces.
	wsSeeds, wsw, err := detectWorkspaces(fsys)
	if err != nil {
		return Result{}, err
	}
	warnings = append(warnings, wsw...)
	for _, warning := range wsw {
		detectionWarnings = append(detectionWarnings, detectionWarningFromString(detOther, warning))
	}
	for _, s := range wsSeeds {
		s.tier = TierWorkspace
		seeds = append(seeds, s)
		if TierWorkspace > highestTier {
			highestTier = TierWorkspace
		}
	}

	// Tier 3 — directory convention.
	conSeeds, conw, err := detectConvention(fsys)
	if err != nil {
		return Result{}, err
	}
	warnings = append(warnings, conw...)
	for _, warning := range conw {
		detectionWarnings = append(detectionWarnings, detectionWarningFromString(detOther, warning))
	}
	for _, s := range conSeeds {
		s.tier = TierConvention
		seeds = append(seeds, s)
		if TierConvention > highestTier {
			highestTier = TierConvention
		}
	}

	// Tier 4 — root floor. Do not manufacture an app for an empty or
	// unrelated repository. This result is consumed by reconcile, so a
	// synthetic root workload would otherwise create a real app from a
	// README-only or malformed source archive.
	if len(seeds) == 0 && hasRootFloorMarker(fsys) {
		seeds = append(seeds, rootFloorSeed(fsys))
		highestTier = TierSingle
	}

	workloads, releaseWarnings, err := foldComposeReleaseServices(mergeByKey(foldCoveredRoots(dropShadowedGoCommands(seeds))))
	if err != nil {
		return Result{}, err
	}
	warnings = append(warnings, releaseWarnings...)
	if err := attachProcfileReleaseCommand(fsys, workloads); err != nil {
		return Result{}, err
	}
	if !opts.withoutProjectConfig {
		projectWarnings, err := applyProjectConfig(fsys, workloads)
		if err != nil {
			return Result{}, err
		}
		warnings = append(warnings, projectWarnings...)
	}
	if opts.HTTPSTransportUnavailable {
		for _, w := range workloads {
			if w.ServiceBindingTransport == ServiceBindingTransportHTTPS {
				return Result{}, fmt.Errorf("reposcan: service %q sets x-gregale-service-transport: https, but %s", w.Name, api.PrivateServiceHTTPSUnavailable)
			}
		}
	}
	warnings = append(warnings, classifyCalledComposeServices(fsys, workloads, opts.ImageListening)...)
	detectionWarnings = append(detectionWarnings, mergedDetectionWarnings(workloads)...)
	sortDetectionWarnings(detectionWarnings)
	sourceTrees := make(map[string]string)
	for i := range workloads {
		digest, err := hashWorkloadSourceWithCache(fsys, workloads[i], sourceTrees)
		if err != nil {
			return Result{}, fmt.Errorf("reposcan: hash workload %q source: %w", workloads[i].Name, err)
		}
		workloads[i].SourceSHA256 = digest
	}
	detectSourceHosts(fsys, workloads, managed)
	sortStableByName(workloads)
	sortManagedByName(managed)

	return Result{
		Workloads:         workloads,
		Managed:           managed,
		Tier:              highestTier,
		Warnings:          append(warnings, serviceNameWarnings(workloads)...),
		DetectionWarnings: detectionWarnings,
	}, nil
}

func attachProcfileReleaseCommand(fsys fs.FS, workloads []Workload) error {
	body, src, err := readFirstValidFile(fsys, []string{nameProcfile})
	if err != nil || body == nil {
		return err
	}
	command, found, err := ParseProcfileReleaseCommand(body)
	if err != nil {
		return fmt.Errorf("reposcan: %s: release: %w", src, err)
	}
	if !found || len(workloads) == 0 {
		return nil
	}
	owner := 0
	for i := 1; i < len(workloads); i++ {
		if strings.EqualFold(workloads[i].Name, keyWeb) {
			owner = i
			break
		}
		if !strings.EqualFold(workloads[owner].Name, keyWeb) && strings.ToLower(workloads[i].Name) < strings.ToLower(workloads[owner].Name) {
			owner = i
		}
	}
	// Two declarations of the migration would run it twice.
	for _, w := range workloads {
		if w.ReleaseService != "" {
			return fmt.Errorf("reposcan: %s: release: %s already runs Compose service %s as its release command; keep one of them", src, w.Name, w.ReleaseService)
		}
	}
	workloads[owner].ReleaseCommand = []string{command}
	workloads[owner].ReleaseCommandShell = true
	return nil
}

func hashWorkloadSource(fsys fs.FS, workload Workload) (string, error) {
	return hashWorkloadSourceWithCache(fsys, workload, make(map[string]string))
}

func hashWorkloadSourceWithCache(fsys fs.FS, workload Workload, sourceTrees map[string]string) (string, error) {
	root := workload.RootDir
	cleanRoot := path.Clean(root)
	if root != "" && root != "." && (!fs.ValidPath(root) || cleanRoot != root) {
		return "", fmt.Errorf("invalid source root %q", root)
	}
	// Workspace, convention and Railpack builds receive the repository, so
	// root lockfiles and sibling packages are build inputs too. Only a Compose
	// Dockerfile build narrows the staged archive to its declared context.
	walkRoot := "."
	if workload.DetectedBy.Detector == DetectorCompose && workload.Image == "" && cleanRoot != "." {
		dockerfile := workload.Dockerfile
		if dockerfile == "" {
			dockerfile = "Dockerfile"
		}
		if info, err := fs.Stat(fsys, path.Join(cleanRoot, dockerfile)); err == nil && !info.IsDir() {
			walkRoot = cleanRoot
		}
	}
	tree, ok := sourceTrees[walkRoot]
	if !ok {
		var err error
		tree, err = hashSourceTree(fsys, walkRoot)
		if err != nil {
			return "", err
		}
		sourceTrees[walkRoot] = tree
	}
	h := sha256.New()
	// The accepted digest is also the retry checkpoint for build-affecting
	// project metadata. Include argument boundaries and the selected root and
	// Dockerfile so a failed enqueue remains retryable even when the source
	// bytes themselves did not move.
	_, _ = fmt.Fprintf(h, "root=%s\x00dockerfile=%s\x00shell=%t\x00release_shell=%t\x00", workload.RootDir, workload.Dockerfile, workload.CommandShell, workload.ReleaseCommandShell)
	if workload.Image != "" {
		_, _ = fmt.Fprintf(h, "image=%s\x00", workload.Image)
	}
	if sum := workload.DockerfileBuild.SHA256(); sum != "" {
		_, _ = fmt.Fprintf(h, "dockerfile_build=%s\x00", sum)
	}
	for _, arg := range workload.Command {
		_, _ = fmt.Fprintf(h, "arg=%d:%s\x00", len(arg), arg)
	}
	for _, arg := range workload.ReleaseCommand {
		_, _ = fmt.Fprintf(h, "release_arg=%d:%s\x00", len(arg), arg)
	}
	_, _ = fmt.Fprintf(h, "context=%s\x00tree=%s\x00", walkRoot, tree)
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashSourceTree(fsys fs.FS, root string) (string, error) {
	h := sha256.New()
	relRoot := root
	if root == "." {
		relRoot = ""
	}
	err := fs.WalkDir(fsys, root, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(name, relRoot), "/")
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00", rel, info.Mode().Perm())
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		_, _ = h.Write(body)
		_, _ = h.Write([]byte{0})
		return nil
	})
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// Keep the existing partial-apply contract: an absent inferred
			// context is reported by staging without blocking valid siblings.
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hasRootFloorMarker reports whether the archive has enough source shape to
// be treated as one root application. Detector-specific manifests already
// produce seeds above; this list covers the simple single-project markers
// that intentionally use the root-floor fallback.
func hasRootFloorMarker(fsys fs.FS) bool {
	for _, marker := range []string{
		"Dockerfile", "dockerfile", "package.json", "requirements.txt",
		"pyproject.toml", "Pipfile", "pipfile", "setup.py", "go.mod",
		"Cargo.toml", "pom.xml",
	} {
		info, err := fs.Stat(fsys, marker)
		if err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

// rootFloorSeed creates the synthetic single-workload seed and enriches it
// with the same read-only framework profile used by deploy and doctor. The
// root-floor detector intentionally remains the identity owner (the project
// scan service scopes its generic name later), while the profile fills the
// fields that a bare marker can establish without executing customer code.
//
// Profile inference is advisory. A malformed optional hosting manifest or an
// unsupported marker must not turn a previously valid root-floor scan into an
// error, so failures leave the conservative legacy seed unchanged.
func rootFloorSeed(fsys fs.FS) workloadSeed {
	seed := workloadSeed{
		name:    keyApp,
		rootDir: "",
		tier:    TierSingle,
		source:  "root-floor",
	}
	profile, err := frameworkprofile.Analyze(fsys)
	if err != nil || profile.Framework == string(markers.FrameworkUnknown) {
		return seed
	}

	// A recognized root framework is an app-shaped HTTP workload for the
	// project scanner. Function-shaped templates are still represented by the
	// existing project workload contract, but no longer appear as unknown.
	seed.class = ClassHTTP
	command := strings.TrimSpace(profile.StartCommand)
	// An inferred Go start is `go run .`, for local runs only: the build
	// compiles the app and its image starts the binary. A command here would
	// replace that.
	if command == "" || command != frameworkprofile.DeployedStartCommand(profile) {
		return seed
	}
	seed.command = []string{command}
	seed.commandShell = true
	seed.commandInferred = !profile.StartFromConfig
	return seed
}

// sortStableByName sorts Workloads in place by Name (case-insensitive,
// deterministic, stable so equal names keep their merge order).
func sortStableByName(ws []Workload) {
	sort.SliceStable(ws, func(i, j int) bool {
		return strings.ToLower(ws[i].Name) < strings.ToLower(ws[j].Name)
	})
}

func sortManagedByName(ms []Managed) {
	sort.SliceStable(ms, func(i, j int) bool {
		return strings.ToLower(ms[i].Name) < strings.ToLower(ms[j].Name)
	})
}
