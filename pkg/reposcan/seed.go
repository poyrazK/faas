package reposcan

import "github.com/onebox-faas/faas/pkg/api"

// detector is the named source that produced a workloadSeed. The
// merge rule uses this as a tiebreak: when two seeds at the same
// tier have the same (RootDir, Name), the lower-detectorPriority
// wins identity (and first-non-empty wins per field). The detector
// is a fixed enum — NOT a free-form source string — so detector
// precedence is a contract detectors cannot accidentally
// renegotiate by changing their source-string format.
type detector uint8

const (
	detOther      detector = iota // convention / workspaces / root floor
	detCompose                    // compose.yaml
	detProcfile                   // Procfile
	detK8s                        // k8s manifests
	detRender                     // render.yaml
	detFly                        // fly.toml
	detServerless                 // serverless.yml
	detAppYaml                    // app.yaml
	detFunctions                  // gregale.yaml functions: (ADR-20261108160000)
)

// detectorPriority is the canonical tiebreak order. Within a tier,
// higher priority wins (Procfile is the most explicit name
// declarer; compose is the most common workload carrier). The
// sentinel values are NON-CONTIGUOUS so a future detector can
// land between two existing ones without renumbering.
func (d detector) priority() uint8 {
	switch d {
	case detCompose:
		return 80
	case detProcfile:
		return 75
	case detK8s:
		return 70
	case detRender:
		return 65
	case detFly:
		return 60
	case detServerless:
		return 55
	case detAppYaml:
		return 50
	case detFunctions:
		return 90
	}
	return 0 // convention / workspaces / root floor
}

// String is the wire name for the detector (issue #742). It is a
// CLOSED vocabulary surfaced on PlanWorkload.detected_by.detector
// and pinned by the OpenAPI enum in api/openapi.yaml — renaming a
// value is a wire-contract change, not a refactor.
//
// detOther is the floor bucket (convention scan, workspace graph,
// root Dockerfile). It reports "other" rather than "" so a consumer
// never has to distinguish "no detector" from "the floor detector";
// every workload the scanner emits came from some detector.
func (d detector) String() string {
	switch d {
	case detCompose:
		return detNameCompose
	case detProcfile:
		return detNameProcfile
	case detK8s:
		return detNameK8s
	case detRender:
		return detNameRender
	case detFly:
		return detNameFly
	case detServerless:
		return detNameServerless
	case detAppYaml:
		return detNameAppYaml
	case detFunctions:
		return detNameFunctions
	case detOther:
		return detNameOther
	}
	return detNameOther
}

// Detector wire names. Kept as named constants rather than inline
// literals because `compose` also appears as a Tier name
// (scan.go::Tier.String) and as a YAML tag (compose.go) — three
// unrelated vocabularies sharing a spelling. Naming them makes a
// future rename of ONE of the three a compile-scoped edit instead of
// a grep-and-hope, and satisfies goconst.
const (
	detNameCompose    = "compose"
	detNameProcfile   = "procfile"
	detNameK8s        = "k8s"
	detNameRender     = "render"
	detNameFly        = "fly"
	detNameServerless = "serverless"
	detNameAppYaml    = "app_yaml"
	detNameFunctions  = "functions"
	detNameOther      = "other"
)

// DetectorCompose is Detection.Detector for a workload a Compose file
// declares. Project apply honors such a service's declared build context
// (ADR-1288).
const DetectorCompose = detNameCompose

// workloadSeed is the internal carrier produced by each tier
// detector before merge.go collapses them into a sorted
// []Workload. Keeping it lighter than Workload makes per-tier
// code shorter (the merge rule fills the empty fields).
type workloadSeed struct {
	tier                Tier
	det                 detector
	source              string // provenance string; carried into Workload.Source
	name                string
	slugPrefix          string // Compose x-gregale-slug-prefix
	startupDeadlineS    int    // Compose x-gregale-startup-deadline or healthcheck timing
	publicAuth          string // Compose x-gregale-public-auth
	rootDir             string
	dockerfile          string
	dockerfileBuild     *api.DockerfileBuildOptions
	goCommand           string
	image               string
	healthcheck         *api.ComposeHealthcheck
	readinessCheck      *api.DeploymentHealthcheck
	ingressSettings     []IngressSetting
	imageProcess        *api.ComposeProcess
	secretFiles         []api.SecretFile
	secretFileSources   map[string]string
	configFiles         []api.ConfigFile
	hostname            string
	extraHosts          []api.HostEntry
	ulimits             []api.Ulimit
	containerOptions    *api.ContainerOptions
	resources           *api.ComposeResources
	scaledToZero        bool // Compose deploy.replicas or scale is 0
	imageSet            bool // explicit image strategy, including a Compose source build
	command             []string
	commandShell        bool
	commandInferred     bool // guessed from the framework, not declared
	dependsOn           []string
	dependsOnConditions map[string]string

	serviceBindingPolicy      ServiceBindingPolicy
	serviceBindingTransport   ServiceBindingTransport
	serviceReliability        map[string]api.ServiceReliabilityPolicy
	previewServiceCallsPolicy PreviewServiceCallsPolicy
	appProtocol               string
	allowedServiceCallers     *[]string
	allowedServiceCallScopes  *api.ServiceCallerScopes
	platformTenantRequired    *bool
	streaming                 *bool
	wakeAhead                 *bool
	access                    string
	renamedFrom               string

	class     Class
	schedule  string
	schedules []CronSchedule
	ports     []int
	// portsLoopback marks Compose ports that are all bound to a loopback
	// address: the service listens but is not published (ADR-20261102192943).
	portsLoopback bool
	// internalPorts are compose expose: listeners (ADR-576); nil = undeclared.
	internalPorts []api.WorkloadPort
	envKeys       []string // KEYS only
	// k8sEnvFrom are a Kubernetes container's envFrom sources, whose keys
	// join envKeys once the whole scan has read them (ADR-20261029093621 §5).
	k8sEnvFrom []k8sEnvFromRef
	// labels are a Kubernetes object's usable metadata.labels.
	labels map[string]string
}

// workloadKey is the merge-by-(RootDir, Name) key. Two seeds with
// the same Key collapse into one Workload during merge.
type workloadKey struct {
	RootDir string
	Name    string
}

func (s workloadSeed) key() workloadKey {
	return workloadKey{RootDir: s.rootDir, Name: s.name}
}

// seedWarning returns a deterministic warning line emitted for a
// seed that came from a non-default source. Keeps the Warning list
// useful for operator debugging without bloating it.
func seedWarning(s workloadSeed) string {
	if s.name == "" {
		return ""
	}
	return "reposcan: " + s.source + ": workload=" + s.name
}
