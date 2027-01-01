package reposcan

import (
	"maps"
	"slices"
	"sort"

	"github.com/onebox-faas/faas/pkg/api"
)

// foldCoveredRoots renames a workspace or convention seed to the one
// explicit workload that builds the same root from source, so mergeByKey
// folds the two into one workload. Without it a Compose service `api`
// building ./services/backend and the workspace package `backend` there
// became two workloads deploying one source (rc.318 field report). A root
// that several explicit workloads build (a Compose web and worker from one
// context) is already covered, so the inferred seed is dropped. A Go module
// command is its own program at that root and stays as it is.
func foldCoveredRoots(seeds []workloadSeed) []workloadSeed {
	builders := map[string][]string{}
	for _, s := range seeds {
		if s.tier == TierCompose && s.image == "" && !slices.Contains(builders[s.rootDir], s.name) {
			builders[s.rootDir] = append(builders[s.rootDir], s.name)
		}
	}
	out := seeds[:0]
	for _, s := range seeds {
		names := builders[s.rootDir]
		if s.tier == TierCompose || s.goCommand != "" || len(names) == 0 || slices.Contains(names, s.name) {
			out = append(out, s)
			continue
		}
		if len(names) == 1 {
			s.name = names[0]
			out = append(out, s)
		}
	}
	return out
}

// mergeByKey collapses workloadSeeds with the same (RootDir, Name)
// into a single Workload. Merge semantics, verbatim from impl
// plan §3.227-231:
//
//   - Identity fields (Name, RootDir, Tier, Source, Dockerfile) come
//     from the highest-priority seed. Priority is (tier desc,
//     detector.priority desc, source asc, rootDir asc) — the
//     detector tag is the load-bearing tiebreak for two seeds at
//     the same tier (e.g. compose + Procfile both naming `web`).
//   - Per-field-fillable fields (Class, Command, Schedule, Ports,
//     EnvKeys) are filled by the first non-empty under the same
//     priority order. The canonical example: a Procfile `web`
//     (TierCompose, detProcfile) fills the class field of a
//     compose `web` (TierCompose, detCompose) when compose didn't
//     set it.
//   - DependsOn is additive: explicit dependency edges from merged
//     detectors are unioned rather than allowing a higher-priority
//     detector to erase them.
//
// Determinism: maps are not safe under -race. Sort seeds by the
// priority key above before iterating so the merge is
// reproducible regardless of slice ordering.
func mergeByKey(seeds []workloadSeed) []Workload {
	sorted := make([]workloadSeed, len(seeds))
	copy(sorted, seeds)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].tier != sorted[j].tier {
			return sorted[i].tier > sorted[j].tier
		}
		if sorted[i].det.priority() != sorted[j].det.priority() {
			return sorted[i].det.priority() > sorted[j].det.priority()
		}
		if sorted[i].rootDir != sorted[j].rootDir {
			return sorted[i].rootDir < sorted[j].rootDir
		}
		return sorted[i].source < sorted[j].source
	})

	// Group seeds by (RootDir, Name) keeping first-arrival order.
	type bucket struct {
		name                string
		rootDir             string
		tier                Tier   // highest tier seen (=first arrival under the sort)
		source              string // highest-tier seed's source
		dockerfile          string // highest-tier seed's dockerfile
		dockerfileBuild     *api.DockerfileBuildOptions
		goCommand           string
		image               string // highest-tier seed's prebuilt image
		healthcheck         *api.ComposeHealthcheck
		readinessCheck      *api.DeploymentHealthcheck
		slugPrefix          string
		startupDeadlineS    int
		publicAuth          string
		ingressSettings     []IngressSetting
		labels              map[string]string
		imageProcess        *api.ComposeProcess
		secretFiles         []api.SecretFile
		secretFileSources   map[string]string
		configFiles         []api.ConfigFile
		hostname            string
		extraHosts          []api.HostEntry
		ulimits             []api.Ulimit
		containerOptions    *api.ContainerOptions
		resources           *api.ComposeResources
		class               Class
		command             []string
		commandShell        bool
		commandInferred     bool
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

		schedules     []CronSchedule
		ports         []int
		portsLoopback bool
		envKeys       []string
		// internalPorts follows the same first-declaration-wins rule.
		internalPorts    []api.WorkloadPort
		internalPortsSet bool
		// Whether each per-field slot is filled. We never overwrite
		// an already-filled field — first non-empty per tier order wins.
		classSet bool
		cmdSet   bool
		schedSet bool
		portsSet bool
		envSet   bool

		serviceBindingPolicySet      bool
		serviceBindingTransportSet   bool
		previewServiceCallsPolicySet bool
		allowedServiceCallersSet     bool
		allowedServiceCallScopesSet  bool

		dfSet     bool
		imageSet  bool
		sourceSet bool
		// det is the detector that won identity — the same first
		// arrival that wins source/tier, so it is set under the
		// sourceSet gate below and never overwritten (issue #742).
		det detector
		// mergedFrom collects the OTHER detectors that landed in
		// this bucket, in first-arrival (= priority) order. A slice
		// rather than a map keeps the output deterministic without
		// a second sort; the cardinality is bounded by the detector
		// enum (8), so the linear contains-check is cheaper than a
		// map allocation per bucket.
		mergedFrom       []string
		mergedCandidates []detectionCandidate
		marker           string
	}
	ordered := make([]workloadKey, 0, len(sorted))
	buckets := make(map[workloadKey]*bucket, len(sorted))

	for _, s := range sorted {
		k := s.key()
		b, ok := buckets[k]
		if !ok {
			b = &bucket{name: s.name, rootDir: s.rootDir}
			buckets[k] = b
			ordered = append(ordered, k)
		}
		// Identity fields — first arrival wins (=highest tier under sort).
		if !b.sourceSet {
			b.source = s.source
			b.tier = s.tier
			b.det = s.det
			b.marker = detectionMarker(s.source)
			b.sourceSet = true
		} else if name := s.det.String(); name != b.det.String() && !containsString(b.mergedFrom, name) {
			// A non-winning seed collapsed into this bucket. Record
			// its detector once. The winner is excluded (it is
			// already Detection.Detector), and a second seed from
			// the SAME detector is not a merge across detectors —
			// e.g. two compose services in one file — so it is
			// deduplicated rather than repeated.
			b.mergedFrom = append(b.mergedFrom, name)
			candidate := detectionCandidate{detector: s.det, marker: detectionMarker(s.source)}
			if !containsDetectionCandidate(b.mergedCandidates, candidate) {
				b.mergedCandidates = append(b.mergedCandidates, candidate)
			}
		}
		if !b.dfSet && s.dockerfile != "" {
			b.dockerfile = s.dockerfile
			b.dfSet = true
		}
		if b.dockerfileBuild == nil && s.dockerfileBuild != nil {
			b.dockerfileBuild = s.dockerfileBuild.Clone()
		}
		if b.goCommand == "" {
			b.goCommand = s.goCommand
		}
		if b.secretFiles == nil && s.secretFiles != nil {
			b.secretFiles = api.CloneSecretFiles(s.secretFiles)
			b.secretFileSources = maps.Clone(s.secretFileSources)
		}
		if b.configFiles == nil && s.configFiles != nil {
			b.configFiles = api.CloneConfigFiles(s.configFiles)
		}
		if b.hostname == "" {
			b.hostname = s.hostname
		}
		if b.extraHosts == nil && s.extraHosts != nil {
			b.extraHosts = api.CloneHostEntries(s.extraHosts)
		}
		if b.ulimits == nil && s.ulimits != nil {
			b.ulimits = api.CloneUlimits(s.ulimits)
		}
		if b.containerOptions == nil && s.containerOptions != nil {
			b.containerOptions = s.containerOptions.Clone()
		}
		if b.resources == nil && s.resources != nil {
			b.resources = s.resources.Clone()
		}
		if b.ingressSettings == nil && s.ingressSettings != nil {
			b.ingressSettings = slices.Clone(s.ingressSettings)
		}
		if b.labels == nil && s.labels != nil {
			b.labels = maps.Clone(s.labels)
		}
		if b.slugPrefix == "" {
			b.slugPrefix = s.slugPrefix
		}
		if b.startupDeadlineS == 0 {
			b.startupDeadlineS = s.startupDeadlineS
		}
		if b.publicAuth == "" {
			b.publicAuth = s.publicAuth
		}
		if !b.imageSet && (s.imageSet || s.image != "") {
			b.image = s.image
			b.healthcheck = s.healthcheck.Clone()
			b.readinessCheck = s.readinessCheck.Clone()
			b.imageProcess = s.imageProcess.Clone()
			b.imageSet = true
		}
		// Per-field: first non-empty wins (and never overwrites).
		if !b.classSet && s.class != "" {
			b.class = s.class
			b.classSet = true
		}
		if !b.cmdSet && len(s.command) > 0 {
			b.command = append([]string(nil), s.command...)
			b.commandShell = s.commandShell
			b.commandInferred = s.commandInferred
			b.cmdSet = true
		}
		// Dependency edges are additive across detectors. A Compose seed
		// may merge with a Procfile/workspace seed for the same workload;
		// retaining the union avoids silently dropping an explicit edge.
		if b.dependsOnConditions == nil && s.dependsOnConditions != nil {
			b.dependsOnConditions = maps.Clone(s.dependsOnConditions)
		}
		for _, dep := range s.dependsOn {
			if !containsString(b.dependsOn, dep) {
				b.dependsOn = append(b.dependsOn, dep)
			}
		}
		if !b.serviceBindingPolicySet && s.serviceBindingPolicy != "" {
			b.serviceBindingPolicy = s.serviceBindingPolicy
			b.serviceBindingPolicySet = true
		}
		if !b.serviceBindingTransportSet && s.serviceBindingTransport != "" {
			b.serviceBindingTransport = s.serviceBindingTransport
			b.serviceBindingTransportSet = true
		}
		if b.serviceReliability == nil && s.serviceReliability != nil {
			b.serviceReliability = s.serviceReliability
		}
		if !b.previewServiceCallsPolicySet && s.previewServiceCallsPolicy != "" {
			b.previewServiceCallsPolicy = s.previewServiceCallsPolicy
			b.previewServiceCallsPolicySet = true
		}
		if b.appProtocol == "" {
			b.appProtocol = s.appProtocol
		}
		if !b.allowedServiceCallersSet && s.allowedServiceCallers != nil {
			callers := append([]string{}, (*s.allowedServiceCallers)...)
			b.allowedServiceCallers = &callers
			b.allowedServiceCallersSet = true
		}
		if !b.allowedServiceCallScopesSet && s.allowedServiceCallScopes != nil {
			b.allowedServiceCallScopes = cloneServiceCallerScopes(s.allowedServiceCallScopes)
			b.allowedServiceCallScopesSet = true
		}
		if b.platformTenantRequired == nil && s.platformTenantRequired != nil {
			value := *s.platformTenantRequired
			b.platformTenantRequired = &value
		}
		if b.streaming == nil && s.streaming != nil {
			value := *s.streaming
			b.streaming = &value
		}
		if b.wakeAhead == nil && s.wakeAhead != nil {
			value := *s.wakeAhead
			b.wakeAhead = &value
		}
		if b.access == "" {
			b.access = s.access
		}
		if b.renamedFrom == "" {
			b.renamedFrom = s.renamedFrom
		}
		if !b.schedSet && (len(s.schedules) > 0 || s.schedule != "") {
			if len(s.schedules) > 0 {
				b.schedules = append([]CronSchedule(nil), s.schedules...)
			} else {
				b.schedules = []CronSchedule{{Expression: s.schedule, Enabled: true}}
			}
			b.schedSet = true
		}
		if !b.portsSet && len(s.ports) > 0 {
			b.ports = append([]int(nil), s.ports...)
			b.portsLoopback = s.portsLoopback
			b.portsSet = true
		}
		if !b.internalPortsSet && s.internalPorts != nil {
			b.internalPorts = append([]api.WorkloadPort{}, s.internalPorts...)
			b.internalPortsSet = true
		}
		if !b.envSet && len(s.envKeys) > 0 {
			b.envKeys = append([]string(nil), s.envKeys...)
			b.envSet = true
		}
	}

	out := make([]Workload, 0, len(ordered))
	for _, k := range ordered {
		b := buckets[k]
		cls := b.class
		composeDefaultWorker := false
		if cls == "" && b.det == detCompose {
			// Compose has no explicit workload-class field. A published
			// port is an unambiguous HTTP service signal; without one the
			// service is a background worker until Scan finds another
			// service calling it (ADR-20261029120000). Run this after all
			// detector fields merge so an explicit Procfile or platform
			// hint wins.
			if len(b.ports) > 0 {
				cls = ClassHTTP
			} else {
				cls = ClassWorker
				composeDefaultWorker = true
			}
		}
		if cls == "" {
			cls = ClassUnknown
		}
		primarySchedule := ""
		if len(b.schedules) > 0 {
			primarySchedule = b.schedules[0].Expression
		}
		out = append(out, Workload{
			Name:                b.name,
			RootDir:             b.rootDir,
			Dockerfile:          b.dockerfile,
			DockerfileBuild:     b.dockerfileBuild.Clone(),
			GoCommand:           goCommandForBuild(b.goCommand, b.dockerfile, b.image, b.dockerfileBuild),
			Image:               b.image,
			Command:             b.command,
			CommandShell:        b.commandShell,
			CommandInferred:     b.commandInferred,
			ImageHealthcheck:    b.healthcheck.Clone(),
			ReadinessCheck:      b.readinessCheck.Clone(),
			SlugPrefix:          b.slugPrefix,
			StartupDeadlineS:    b.startupDeadlineS,
			PublicAuthMode:      b.publicAuth,
			IngressSettings:     slices.Clone(b.ingressSettings),
			Labels:              maps.Clone(b.labels),
			ImageProcess:        b.imageProcess.Clone(),
			SecretFiles:         api.CloneSecretFiles(b.secretFiles),
			SecretFileSources:   maps.Clone(b.secretFileSources),
			ConfigFiles:         api.CloneConfigFiles(b.configFiles),
			Hostname:            b.hostname,
			ExtraHosts:          api.CloneHostEntries(b.extraHosts),
			Ulimits:             api.CloneUlimits(b.ulimits),
			ContainerOptions:    b.containerOptions.Clone(),
			Resources:           b.resources.Clone(),
			DependsOn:           b.dependsOn,
			DependsOnConditions: maps.Clone(b.dependsOnConditions),

			ServiceBindingPolicy:      b.serviceBindingPolicy,
			ServiceBindingTransport:   b.serviceBindingTransport,
			ServiceReliability:        b.serviceReliability,
			PreviewServiceCallsPolicy: b.previewServiceCallsPolicy,
			AppProtocol:               b.appProtocol,
			AllowedServiceCallers:     b.allowedServiceCallers,
			AllowedServiceCallScopes:  b.allowedServiceCallScopes,
			PlatformTenantRequired:    b.platformTenantRequired,
			Streaming:                 b.streaming,
			WakeAhead:                 b.wakeAhead,
			Access:                    b.access,
			RenamedFrom:               b.renamedFrom,
			Unpublished:               b.det == detCompose && (len(b.ports) == 0 || b.portsLoopback),
			InternalPorts:             b.internalPorts,

			Class:                cls,
			composeDefaultWorker: composeDefaultWorker,
			Schedule:             primarySchedule,
			Schedules:            append([]CronSchedule(nil), b.schedules...),
			Ports:                b.ports,
			EnvKeys:              b.envKeys,
			Source:               b.source,
			Tier:                 b.tier,
			DetectedBy: Detection{
				Detector:         b.det.String(),
				Priority:         b.det.priority(),
				MergedFrom:       b.mergedFrom,
				Marker:           b.marker,
				mergedCandidates: b.mergedCandidates,
			},
		})
	}
	return out
}

func cloneServiceCallerScopes(value *api.ServiceCallerScopes) *api.ServiceCallerScopes {
	if value == nil {
		return nil
	}
	clone := make(api.ServiceCallerScopes, len(*value))
	for caller, scope := range *value {
		clone[caller] = api.ServiceCallScope{
			Methods:      append([]string(nil), scope.Methods...),
			PathPrefixes: append([]string(nil), scope.PathPrefixes...),
		}
	}
	return &clone
}

func containsDetectionCandidate(xs []detectionCandidate, want detectionCandidate) bool {
	for _, candidate := range xs {
		if candidate.detector == want.detector && candidate.marker == want.marker {
			return true
		}
	}
	return false
}

// containsString is the linear membership check used by the
// mergedFrom accumulator. The slice is bounded by the detector enum
// (8 values), so this beats a per-bucket map allocation.
func containsString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
