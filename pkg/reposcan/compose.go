package reposcan

import (
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	"gopkg.in/yaml.v3"
)

// ComposeLoopbackPortWarning explains why a loopback-only Compose mapping
// produces an internal service. It is part of the scan's text response.
const ComposeLoopbackPortWarning = "ports are bound to a loopback address, which publishes them only on the machine running Compose; the service is internal, with no public URL (remove the address to publish it)"

// composeCandidate is the loose, decoded shape of one
// docker-compose services entry. The decoder stays non-strict; keys the scan
// does not apply are reported per service by composeServiceKeyWarnings
// (ADR-1337) instead of being dropped silently.
//
// Build is `any` because compose supports three shapes:
//
//	build: ./path                      (string → context shorthand)
//	build: {context: ./path}           (object form)
//	build:
//	  context: ./path
//	  dockerfile: Dockerfile           (object form with separate dockerfile key)
//
// A typed struct forces unmarshal errors; `any` lets the helper
// buildFromAny() below disambiguate all three.
type composeCandidate struct {
	Name        string   `yaml:"-"`
	Build       any      `yaml:"build"`
	Command     any      `yaml:"command"`    // string OR []string
	DependsOn   any      `yaml:"depends_on"` // []string OR map[string]any
	Ports       []any    `yaml:"ports"`      // "8080:80", 8080, {"target": 8080, …}
	Expose      []any    `yaml:"expose"`     // "6379", 6379, "6379/tcp": internal-only listeners (ADR-576)
	EnvFile     any      `yaml:"env_file"`
	Environment any      `yaml:"environment"`
	Healthcheck any      `yaml:"healthcheck"`
	Image       string   `yaml:"image"`
	Profiles    []string `yaml:"profiles"`
	Secrets     any      `yaml:"secrets"` // names or {source, target, mode}; written to /run/secrets
	Configs     any      `yaml:"configs"` // names or {source, target, mode}; baked into the app layer
	// Hostname and ExtraHosts are applied by the guest (ADR-20261208090000).
	Hostname   any `yaml:"hostname"`
	ExtraHosts any `yaml:"extra_hosts"`
	// Ulimits are set on the app process by the guest (ADR-20261208170000).
	Ulimits any `yaml:"ulimits"`
	// Sysctls, CapAdd, CapDrop, ShmSize, Tmpfs and the tmpfs-type Volumes
	// are applied by the guest (ADR-20261213183620).
	Sysctls any `yaml:"sysctls"`
	CapAdd  any `yaml:"cap_add"`
	CapDrop any `yaml:"cap_drop"`
	ShmSize any `yaml:"shm_size"`
	Tmpfs   any `yaml:"tmpfs"`
	Volumes any `yaml:"volumes"`
	// interpolationWarnings are keys left out because they could not be
	// interpolated: keys the scan used to ignore never fail it.
	interpolationWarnings []string
	// Resources and replicas (ADR-20261023120000); deploy wins over the
	// service-level keys.
	Deploy   any `yaml:"deploy"`
	Scale    any `yaml:"scale"`
	MemLimit any `yaml:"mem_limit"`
	CPUs     any `yaml:"cpus"`

	// Process overrides for prebuilt images (ADR-1337).
	Entrypoint      any    `yaml:"entrypoint"` // string OR []string; empty clears
	User            any    `yaml:"user"`       // name, uid, or user:group
	WorkingDir      string `yaml:"working_dir"`
	StopSignal      string `yaml:"stop_signal"`
	StopGracePeriod any    `yaml:"stop_grace_period"`

	ServiceBindingPolicy      string                                  `yaml:"x-gregale-service-policy"`
	ServiceBindingTransport   string                                  `yaml:"x-gregale-service-transport"`
	ServiceReliability        map[string]api.ServiceReliabilityPolicy `yaml:"x-gregale-service-reliability"`
	PreviewServiceCallsPolicy string                                  `yaml:"x-gregale-preview-calls"`
	AppProtocol               string                                  `yaml:"x-gregale-app-protocol"`
	AllowedServiceCallers     *[]string                               `yaml:"x-gregale-allow-callers"`
	AllowedServiceCallScopes  *api.ServiceCallerScopes                `yaml:"x-gregale-allow-call-scopes"`
	PlatformTenantRequired    *bool                                   `yaml:"x-gregale-platform-tenant-required"`
	// Streaming and WakeAhead set the app's response streaming and
	// service wake-ahead from the Compose file, as `gregale app <slug>
	// --streaming-enabled` and `gregale app wake-ahead <slug> on` do.
	Streaming *bool `yaml:"x-gregale-streaming"`
	WakeAhead *bool `yaml:"x-gregale-wake-ahead"`
	// Access opens the service's public URL to everyone ("public") or keeps
	// the Gregale API key requirement ("key"), as `access:` under
	// project.services in gregale.yaml does (ADR-20261124090000).
	Access string `yaml:"x-gregale-access"`
	// RenamedFrom names the service this one was called before, so a
	// rename keeps its app (ADR-20261029090000).
	RenamedFrom string `yaml:"x-gregale-renamed-from"`
	// StartupDeadline is x-gregale-startup-deadline: seconds or a duration
	// the service may take to become ready (retail-store feedback A5).
	StartupDeadline any `yaml:"x-gregale-startup-deadline"`
	// PublicAuth is x-gregale-public-auth: open or bearer for the service's
	// public URL, replacing the plan default.
	PublicAuth string `yaml:"x-gregale-public-auth"`
}

// buildFromAny returns (context, dockerfile, present) from any
// of the three compose build: shapes.
func buildFromAny(v any) (string, string, bool, error) {
	switch x := v.(type) {
	case nil:
		return "", "", false, nil
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return "", "", false, nil
		}
		return normalizeComposeRelativePath(s), "", true, nil
	case map[string]any:
		ctx, _ := x["context"].(string)
		rawDockerfile, _ := x["dockerfile"].(string)
		ctx = normalizeComposeRelativePath(ctx)
		df := normalizeComposeRelativePath(rawDockerfile)
		if strings.TrimSpace(rawDockerfile) != "" && df == "" {
			return "", "", false, fmt.Errorf("dockerfile path must name a file")
		}
		_, hasInline := x["dockerfile_inline"]
		if hasInline && df != "" {
			// Compose refuses both too: neither one would be the build's.
			return "", "", false, fmt.Errorf("set build.dockerfile or build.dockerfile_inline, not both")
		}
		if ctx == "" && df == "" {
			// Compose defaults the context to the project directory; a
			// declaration with only build options still builds it.
			_, hasArgs := x["args"]
			_, hasTarget := x["target"]
			if !hasArgs && !hasTarget && !hasInline {
				return "", "", false, nil
			}
			ctx = "."
		}
		return ctx, df, true, nil
	}
	return "", "", false, fmt.Errorf("unsupported build declaration")
}

func normalizeComposeRelativePath(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value = strings.TrimSpace(strings.TrimPrefix(value, "./"))
	clean := path.Clean(value)
	if clean == "." {
		return "."
	}
	return clean
}

// rawComposeDoc decodes the resolved document loosely so per-service keys can
// be classified. An empty document decodes to an empty map.
func rawComposeDoc(body []byte) (map[string]any, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(body, &doc); err != nil {
		return nil, err
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}

type composeDoc struct {
	Services map[string]composeCandidate `yaml:"services"`
	// ServiceBindingPolicy is the project-wide x-gregale-service-policy: the
	// policy of every deployable service that sets none (ADR-20261022111119).
	ServiceBindingPolicy string `yaml:"x-gregale-service-policy"`
	// SlugPrefix is the top-level x-gregale-slug-prefix: new apps for this
	// file's services are named <prefix><service>, so short service names
	// (ui, cart) need not be globally unique app names. Service names, and
	// the <service>.svc.gregale addresses built from them, are unchanged.
	SlugPrefix string `yaml:"x-gregale-slug-prefix"`
	// PublicAuth is the top-level x-gregale-public-auth: the public auth
	// mode of every service that sets none.
	PublicAuth string `yaml:"x-gregale-public-auth"`
}
type composeRoot struct {
	Compose composeDoc `yaml:"compose"`
}

// composeFileNames — the canonical compose filename set (impl plan §3).
var composeFileNames = []string{
	nameComposeYAML,
	nameComposeYML,
	nameDockerComposeYML,
	nameDockerComposeYAML,
}

// resolveCompose reads the Compose model detectCompose decodes: the first
// present compose file, merged with its automatic override, with extends and
// include resolved. It returns nil links when the source has no compose file,
// and the root .env values the model interpolates with.
func resolveCompose(fsys fs.FS) (*composeLinks, map[string]string, error) {
	body, src, err := readFirstValidFile(fsys, composeFileNames)
	if err != nil || body == nil {
		return nil, nil, err
	}
	resolved, sources, err := resolveComposeFiles(fsys, body, src)
	if err != nil {
		return nil, nil, err
	}
	composeEnv, err := readComposeEnv(fsys)
	if err != nil {
		return nil, nil, err
	}
	links, err := resolveComposeLinks(fsys, resolved, sources, composeEnv)
	if err != nil {
		return nil, nil, err
	}
	return &links, composeEnv, nil
}

// ResolvedCompose returns the Compose YAML a scan deploys from, after the
// automatic override, extends and include are applied, and the files it came
// from ("compose.yaml + compose.override.yaml"). Workload.Source names a
// Compose service as that source, ": ", and the service name. A source
// without a compose file returns a nil body.
func ResolvedCompose(fsys fs.FS) ([]byte, string, error) {
	links, _, err := resolveCompose(fsys)
	if err != nil || links == nil {
		return nil, "", err
	}
	return links.body, strings.Join(links.sources, " + "), nil
}

// detectCompose reads the first present compose file from the
// candidate list, decodes services, and emits one workloadSeed per
// service plus one Managed for a denylisted prebuilt image (without
// build:). Stateless image services use the existing OCI deployment path.
//
// Env-key hygiene: environment can be `map[string]string` (KEY:
// value), `[]string` (KEY alone or KEY=value), or absent. We pull
// only the KEY portion; values are intentionally dropped per §11
// (never log secrets).
func detectCompose(fsys fs.FS) ([]workloadSeed, []Managed, []string, error) {
	links, composeEnv, err := resolveCompose(fsys)
	if err != nil || links == nil {
		// nil links: not present in this tarball — quiet skip
		return nil, nil, nil, err
	}
	resolved, sources, linkWarnings := links.body, links.sources, links.warnings
	src := strings.Join(sources, " + ")
	var c composeDoc
	if err := yaml.Unmarshal(resolved, &c); err != nil {
		return nil, nil, nil, fmt.Errorf("reposcan: parse %s: %w", src, err)
	}
	rawDoc, err := rawComposeDoc(resolved)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reposcan: parse %s: %w", src, err)
	}
	if len(c.Services) == 0 {
		// Try the wrapped form.
		var r composeRoot
		if err := yaml.Unmarshal(resolved, &r); err != nil || len(r.Compose.Services) == 0 {
			// Same warn-and-skip semantics; the wrapped form
			// also failed to find any services — quiet skip.
			return nil, nil, nil, nil //nolint:nilerr
		}
		c = r.Compose
		rawDoc, _ = rawDoc["compose"].(map[string]any)
	}
	rawServices, _ := rawDoc["services"].(map[string]any)

	// Deterministic service ordering.
	svcNames := make([]string, 0, len(c.Services))
	for n := range c.Services {
		if n != "" {
			svcNames = append(svcNames, n)
		}
	}
	sort.Strings(svcNames)

	var (
		seeds    []workloadSeed
		managed  []Managed
		warnings []string
	)
	warnings = append(warnings, linkWarnings...)
	topSecrets, _ := rawDoc["secrets"].(map[string]any)
	// file: paths are interpolated like configs, so `gregale deploy` reads
	// the file Compose would (ADR-20261213183620). A value that cannot be
	// interpolated keeps the raw definitions, as before.
	if resolved, resolveErr := resolveComposeConfigDefinitions(topSecrets, composeEnv, ".", src); resolveErr == nil {
		topSecrets = resolved
	} else {
		warnings = append(warnings, "reposcan: "+src+": secrets: "+resolveErr.Error())
	}
	rootConfigs, _ := rawDoc["configs"].(map[string]any)
	topConfigs, err := resolveComposeConfigDefinitions(rootConfigs, composeEnv, ".", src)
	if err != nil {
		return nil, nil, nil, err
	}
	for name, definition := range links.configs {
		if _, declared := topConfigs[name]; !declared {
			if topConfigs == nil {
				topConfigs = map[string]any{}
			}
			topConfigs[name] = definition
		}
	}
	projectPolicy, err := interpolateComposeString(c.ServiceBindingPolicy, composeEnv, src, "(top level)", "x-gregale-service-policy")
	if err != nil {
		return nil, nil, nil, err
	}
	projectServiceBindingPolicy, err := normalizeServiceBindingPolicy(projectPolicy)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("reposcan: %s: %w", src, err)
	}
	slugPrefix, err := interpolateComposeString(c.SlugPrefix, composeEnv, src, "(top level)", "x-gregale-slug-prefix")
	if err != nil {
		return nil, nil, nil, err
	}
	if err := ValidateSlugPrefix(slugPrefix); err != nil {
		return nil, nil, nil, fmt.Errorf("reposcan: %s: x-gregale-slug-prefix: %w", src, err)
	}
	activeProfiles := composeActiveProfiles(composeEnv)
	renamedBy := make(map[string]string)
	for _, name := range svcNames {
		s := c.Services[name]
		if !activeProfiles.enables(s.Profiles) {
			warnings = append(warnings, fmt.Sprintf("reposcan: %s: %s skipped because profiles %s are not active; list one in COMPOSE_PROFILES in .env to deploy it",
				src, name, strings.Join(s.Profiles, ",")))
			continue
		}
		// An included service interpolates with its own project's values
		// (ADR-20261025090000).
		serviceEnv := links.envFor(name, composeEnv)
		raw := s
		if err := interpolateComposeCandidate(&s, serviceEnv, src, name); err != nil {
			datastore, skipped := skippedDatastoreCandidate(raw, serviceEnv, src, name, err)
			if !skipped {
				return nil, nil, nil, err
			}
			s = datastore
		}
		ctx, df, hasBuild, buildErr := buildFromAny(s.Build)
		if buildErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s has invalid build configuration: %w", src, name, buildErr)
		}
		if s.Build != nil && !hasBuild {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s build configuration resolved empty", src, name)
		}
		image := ""
		_, isManaged := denylistKind(s.Image)
		if !hasBuild && s.Image != "" && !isManaged {
			ref, err := oci.ParseReference(s.Image)
			if err != nil || strings.HasSuffix(s.Image, ":") || !api.ValidProjectImage(ref.String()) {
				return nil, nil, nil, fmt.Errorf("reposcan: %s: %s has invalid image reference", src, name)
			}
			image = ref.String()
		}
		hasWorkload := hasBuild || image != ""
		serviceBindingPolicy, policyErr := normalizeServiceBindingPolicy(s.ServiceBindingPolicy)
		if policyErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, policyErr)
		}
		if !hasWorkload && serviceBindingPolicy != "" {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-service-policy requires a deployable workload", src, name)
		}
		if serviceBindingPolicy == "" && hasWorkload {
			serviceBindingPolicy = projectServiceBindingPolicy
		}
		serviceBindingTransport, transportErr := normalizeServiceBindingTransport(s.ServiceBindingTransport)
		if transportErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, transportErr)
		}
		if !hasWorkload && serviceBindingTransport != "" {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-service-transport requires a deployable workload", src, name)
		}
		reliability, reliabilityErr := api.NormalizeServiceReliabilityPolicies(s.ServiceReliability, api.ServiceBindingsForTargets(dependencyNames(s.DependsOn)))
		if reliabilityErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, reliabilityErr)
		}
		if !hasWorkload && len(reliability) > 0 {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-service-reliability requires a deployable workload", src, name)
		}
		previewServiceCallsPolicy, previewPolicyErr := normalizePreviewServiceCallsPolicy(s.PreviewServiceCallsPolicy)
		if previewPolicyErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, previewPolicyErr)
		}
		if !hasWorkload && previewServiceCallsPolicy != "" {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-preview-calls requires a deployable workload", src, name)
		}
		appProtocol, appProtocolErr := normalizeComposeAppProtocol(s.AppProtocol)
		if appProtocolErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, appProtocolErr)
		}
		if !hasWorkload && appProtocol != "" {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-app-protocol requires a deployable workload", src, name)
		}
		allowedCallers, callersErr := normalizeAllowedServiceCallers(s.AllowedServiceCallers)
		if callersErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, callersErr)
		}
		if !hasWorkload && allowedCallers != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-allow-callers requires a deployable workload", src, name)
		}
		allowedCallScopes, scopesErr := normalizeAllowedServiceCallScopes(s.AllowedServiceCallScopes)
		if scopesErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, scopesErr)
		}
		if !hasWorkload && allowedCallScopes != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-allow-call-scopes requires a deployable workload", src, name)
		}
		if !hasWorkload && s.PlatformTenantRequired != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-platform-tenant-required requires a deployable workload", src, name)
		}
		if !hasWorkload && s.Streaming != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-streaming requires a deployable workload", src, name)
		}
		if !hasWorkload && s.WakeAhead != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-wake-ahead requires a deployable workload", src, name)
		}
		access, accessErr := NormalizeServiceAccess(s.Access)
		if accessErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-access: %w", src, name, accessErr)
		}
		if !hasWorkload && access != "" {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s x-gregale-access requires a deployable workload", src, name)
		}
		conditions, dependencyErr := composeDependencyConditions(s.DependsOn)
		if dependencyErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, dependencyErr)
		}
		renamedFrom, renameErr := composeRenamedFrom(c.Services, name, s.RenamedFrom, hasWorkload, renamedBy)
		if renameErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, renameErr)
		}
		command, commandShell := commandSpec(s.Command)
		if hasBuild {
			if (ctx != "" && !fs.ValidPath(ctx)) || strings.HasPrefix(ctx, "../") ||
				(df != "" && (!fs.ValidPath(df) || strings.HasPrefix(df, "../"))) {
				return nil, nil, nil, fmt.Errorf("reposcan: %s: %s has invalid build context or Dockerfile path", src, name)
			}
			if df != "" {
				dockerfilePath := path.Join(ctx, df)
				info, statErr := fs.Stat(fsys, dockerfilePath)
				if statErr != nil || info.IsDir() {
					return nil, nil, nil, fmt.Errorf("reposcan: %s: %s Dockerfile %q does not exist in build context", src, name, df)
				}
			}
		}
		if !hasBuild && s.Image == "" {
			warnings = append(warnings, "reposcan: "+src+": "+name+
				" has no build: or image: — skipping")
			continue
		}
		if !hasBuild && isManaged {
			if hint, ok := denylistKind(s.Image); ok {
				entry := Managed{
					Name:    name,
					Kind:    imageBase(s.Image),
					EnvHint: hint,
					Source:  src + ": " + name,
					Image:   s.Image,
				}
				// A valkey image is the same managed cache as redis; as
				// kind "valkey" it was never provided (prod hunt
				// 2026-12-05).
				if entry.Kind == "valkey" {
					entry.Kind = "redis"
				}
				if entry.Kind == "redis" {
					entry.MemoryMB, entry.EvictionPolicy = composeRedisSettings(s, command)
				}
				managed = append(managed, entry)
			}
			continue
		}
		rawService, _ := rawServices[name].(map[string]any)
		for _, warning := range composeServiceKeyWarnings(rawService) {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
		}
		var process *api.ComposeProcess
		var dockerfileBuild *api.DockerfileBuildOptions
		// The healthcheck override applies to prebuilt and built images alike
		// (ADR-20261019195000): imaged merges it onto the image's HEALTHCHECK.
		healthcheck, err := composeHealthcheck(s.Healthcheck)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, err)
		}
		if warning := composeStartupDeadlineWarning(fsys, healthcheck); warning != "" {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
		}
		startupDeadlineS, startupNote, err := composeStartupDeadline(fsys, s.StartupDeadline, healthcheck)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, err)
		}
		if startupNote != "" {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+startupNote)
		}
		publicAuth, err := composePublicAuth(s.PublicAuth, c.PublicAuth)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, err)
		}
		process, err = composeProcess(s, len(command) > 0)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, err)
		}
		if image == "" {
			// A built service takes the same overrides (ADR-20261022160000):
			// its entrypoint joins the start command, and imaged applies the
			// rest to the built image.
			command, commandShell, process = builtServiceProcess(process, command, commandShell)
			rawBuild, _ := rawService["build"].(map[string]any)
			var buildWarnings []string
			serviceImage := composeServiceImageResolver(name, func(target string) (string, bool, bool, error) {
				return composeServiceImageOf(c.Services, target, activeProfiles, links.envFor(target, composeEnv), src)
			})
			dockerfileBuild, buildWarnings, err = composeDockerfileBuild(fsys, s.Build, rawBuild, serviceEnv, topSecrets, ctx, df, serviceImage)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, err)
			}
			for _, warning := range buildWarnings {
				warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
			}
		}
		secretFiles, secretFileSources, secretWarnings, err := composeSecretFiles(s.Secrets, topSecrets)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, err)
		}
		for _, warning := range secretWarnings {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
		}
		configFiles, configWarnings, err := composeConfigFiles(fsys, s.Configs, topConfigs)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, err)
		}
		for _, warning := range configWarnings {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
		}
		hostname, err := composeHostname(s.Hostname)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, err)
		}
		extraHosts, hostWarnings, err := composeExtraHosts(s.ExtraHosts)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, err)
		}
		for _, warning := range hostWarnings {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
		}
		ulimits, ulimitWarning := composeServiceUlimits(s.Ulimits)
		if ulimitWarning != "" {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+ulimitWarning)
		}
		for _, warning := range s.interpolationWarnings {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
		}
		containerOptions, optionWarnings := composeContainerOptions(s)
		for _, warning := range optionWarnings {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
		}
		resources, resourceWarnings, err := composeResources(s)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, err)
		}
		for _, warning := range resourceWarnings {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
		}
		fileEnvKeys, envFileWarnings, envFileErr := composeEnvFileKeys(fsys, s.EnvFile)
		if envFileErr != nil {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: %w", src, name, envFileErr)
		}
		for _, warning := range envFileWarnings {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
		}
		internalPorts, exposeWarnings := parseExpose(s.Expose)
		for _, warning := range exposeWarnings {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+warning)
		}
		// The container side of each mapping is the port the service listens
		// on, for a built service as for an image (ADR-20261103112845);
		// reconcile makes the first one the serving port.
		ports := parseImagePorts(s.Ports)
		// Docker publishes a loopback-bound port only to the machine running
		// Compose, so the service stays internal (ADR-20261102192943).
		portsLoopback := len(ports) > 0 && composePortsLoopbackOnly(s.Ports)
		if portsLoopback {
			warnings = append(warnings, "reposcan: "+src+": "+name+": "+ComposeLoopbackPortWarning)
		}
		// build: path — emit a workloadSeed. Class stays empty so an
		// explicit hint from another detector can fill it. If no hint
		// exists, mergeByKey infers HTTP from a published port and worker
		// otherwise.
		// A curl/wget fetch of the serving port becomes a host-side HTTP
		// readiness check, so the image needs no curl (feedback B2).
		var readinessCheck *api.DeploymentHealthcheck
		servingPort := 0
		if len(ports) > 0 {
			servingPort = ports[0]
		} else if len(internalPorts) > 0 {
			servingPort = internalPorts[0].Port
		}
		if probe, replaced, converted := composeHTTPReadiness(healthcheck, servingPort); converted {
			readinessCheck, healthcheck = probe, replaced
			warnings = append(warnings, "reposcan: "+src+": "+name+": healthcheck runs as an HTTP readiness check of "+probe.Path+" from the platform; the image needs no curl or wget for it")
		}
		if slugPrefix != "" && !api.ValidAppSlug(slugPrefix+name) {
			return nil, nil, nil, fmt.Errorf("reposcan: %s: %s: x-gregale-slug-prefix %q makes app name %q, which is not a valid app name (3-40 lowercase letters, digits and hyphens)", src, name, slugPrefix, slugPrefix+name)
		}
		seeds = append(seeds, workloadSeed{
			name:                name,
			slugPrefix:          slugPrefix,
			startupDeadlineS:    startupDeadlineS,
			publicAuth:          publicAuth,
			rootDir:             ctx,
			dockerfile:          df,
			dockerfileBuild:     dockerfileBuild,
			image:               image,
			imageSet:            true,
			healthcheck:         healthcheck,
			readinessCheck:      readinessCheck,
			imageProcess:        process,
			secretFiles:         secretFiles,
			secretFileSources:   secretFileSources,
			configFiles:         configFiles,
			hostname:            hostname,
			extraHosts:          extraHosts,
			ulimits:             ulimits,
			containerOptions:    containerOptions,
			resources:           resources,
			scaledToZero:        composeScaledToZero(s),
			command:             command,
			commandShell:        commandShell,
			dependsOn:           dependencyNames(s.DependsOn),
			dependsOnConditions: conditions,

			serviceBindingPolicy:      serviceBindingPolicy,
			serviceBindingTransport:   serviceBindingTransport,
			serviceReliability:        reliability,
			previewServiceCallsPolicy: previewServiceCallsPolicy,
			appProtocol:               appProtocol,
			allowedServiceCallers:     allowedCallers,
			allowedServiceCallScopes:  allowedCallScopes,
			platformTenantRequired:    s.PlatformTenantRequired,
			streaming:                 s.Streaming,
			wakeAhead:                 s.WakeAhead,
			access:                    access,
			renamedFrom:               renamedFrom,

			ports:         ports,
			portsLoopback: portsLoopback,
			internalPorts: internalPorts,
			envKeys:       mergeEnvKeys(envKeys(s.Environment), fileEnvKeys),
			source:        src + ": " + name,
		})
	}
	warnings = append(warnings, relaxDatastoreHealthGates(src, seeds, managed)...)
	if err := markComposeImageExports(seeds); err != nil {
		return nil, nil, nil, fmt.Errorf("reposcan: %s: %w", src, err)
	}
	return seeds, managed, warnings, nil
}

// relaxDatastoreHealthGates turns a service_healthy gate on a Compose
// datastore (postgres, redis, …) into a plain service_started dependency.
// Gregale does not run the datastore as a service, so no deployment of it
// could become healthy; the dependency stays, so the service still gets the
// datastore's variable (ADR-20261102192943).
func relaxDatastoreHealthGates(src string, seeds []workloadSeed, managed []Managed) []string {
	datastores := make(map[string]bool, len(managed))
	for _, m := range managed {
		datastores[strings.ToLower(m.Name)] = true
	}
	var warnings []string
	for i := range seeds {
		for _, name := range slices.Sorted(maps.Keys(seeds[i].dependsOnConditions)) {
			if !datastores[name] || seeds[i].dependsOnConditions[name] != api.ComposeDependencyHealthy {
				continue
			}
			seeds[i].dependsOnConditions[name] = api.ComposeDependencyStarted
			warnings = append(warnings, fmt.Sprintf("reposcan: %s: %s: depends_on %s waits for service_healthy, but %s is a datastore Gregale does not run as a service, so the deploy does not wait for it; make %s retry its connection until %s answers",
				src, seeds[i].name, name, name, seeds[i].name, name))
		}
	}
	return warnings
}

// composePortsLoopbackOnly reports whether every entry of a Compose ports:
// list binds a loopback host address: "127.0.0.1:8081:8080",
// "[::1]:8081:8080", "localhost:8081:8080", or host_ip in the long form.
func composePortsLoopbackOnly(items []any) bool {
	if len(items) == 0 {
		return false
	}
	for _, item := range items {
		host := ""
		switch value := item.(type) {
		case string:
			host = composePortHostIP(value)
		case map[string]any:
			host, _ = value["host_ip"].(string)
		}
		if !loopbackHost(host) {
			return false
		}
	}
	return true
}

// composePortHostIP returns the host address of a short-form port mapping
// ("HOST:PUBLISHED:TARGET[/PROTO]"), or "" when it names none.
func composePortHostIP(spec string) string {
	spec = strings.TrimSpace(spec)
	if strings.HasPrefix(spec, "[") {
		if end := strings.IndexByte(spec, ']'); end > 0 {
			return spec[1:end]
		}
		return ""
	}
	if parts := strings.Split(spec, ":"); len(parts) == 3 {
		return parts[0]
	}
	return ""
}

func loopbackHost(host string) bool {
	host = strings.TrimSpace(host)
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

func normalizeServiceBindingTransport(value string) (ServiceBindingTransport, error) {
	switch normalized := strings.ToLower(strings.TrimSpace(value)); normalized {
	case "":
		return "", nil
	case string(ServiceBindingTransportHTTP):
		return ServiceBindingTransportHTTP, nil
	case string(ServiceBindingTransportHTTPS):
		return ServiceBindingTransportHTTPS, nil
	default:
		return "", fmt.Errorf("x-gregale-service-transport must be http or https")
	}
}

func normalizeServiceBindingPolicy(value string) (ServiceBindingPolicy, error) {
	switch normalized := strings.ToLower(strings.TrimSpace(value)); normalized {
	case "":
		return "", nil
	case string(ServiceBindingPolicyAccount):
		return ServiceBindingPolicyAccount, nil
	case string(ServiceBindingPolicyDeclared):
		return ServiceBindingPolicyDeclared, nil
	case string(ServiceBindingPolicyProject):
		return ServiceBindingPolicyProject, nil
	default:
		return "", fmt.Errorf("x-gregale-service-policy must be project, declared or account")
	}
}

// normalizeComposeAppProtocol validates x-gregale-app-protocol, the wire
// protocol a service serves (ADR-20261105095300): http1, http2 or grpc. A
// gRPC service needs grpc so the platform reaches it over HTTP/2, publicly
// and from its siblings; empty keeps the app's protocol.
func normalizeComposeAppProtocol(value string) (string, error) {
	switch protocol := strings.ToLower(strings.TrimSpace(value)); protocol {
	case "", "http1", "http2", "grpc":
		return protocol, nil
	default:
		return "", fmt.Errorf("x-gregale-app-protocol %q must be http1, http2 or grpc", value)
	}
}

func normalizePreviewServiceCallsPolicy(value string) (PreviewServiceCallsPolicy, error) {
	switch normalized := strings.ToLower(strings.TrimSpace(value)); normalized {
	case "":
		return "", nil
	case string(PreviewServiceCallsAllow):
		return PreviewServiceCallsAllow, nil
	case string(PreviewServiceCallsDeny):
		return PreviewServiceCallsDeny, nil
	default:
		return "", fmt.Errorf("x-gregale-preview-calls must be allow or deny")
	}
}

// An absent extension keeps the legacy same-account target policy. An
// explicitly empty array is a deny-all policy and must remain non-nil.
func normalizeAllowedServiceCallers(value *[]string) (*[]string, error) {
	if value == nil {
		return nil, nil
	}
	callers, err := api.NormalizeAllowedServiceCallers(*value)
	if err != nil {
		return nil, fmt.Errorf("x-gregale-allow-callers: %w", err)
	}
	return &callers, nil
}

func normalizeAllowedServiceCallScopes(value *api.ServiceCallerScopes) (*api.ServiceCallerScopes, error) {
	if value == nil {
		return nil, nil
	}
	scopes, err := api.NormalizeServiceCallerScopes(*value)
	if err != nil {
		return nil, fmt.Errorf("x-gregale-allow-call-scopes: %w", err)
	}
	return &scopes, nil
}

// dependencyNames normalizes Compose's short and long depends_on forms.
// Conditions are captured separately by composeDependencyConditions. Names
// are sorted and deduplicated for stable ordering and service bindings.
func dependencyNames(v any) []string {
	var names []string
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			if name, ok := item.(string); ok && strings.TrimSpace(name) != "" {
				names = append(names, strings.TrimSpace(name))
			}
		}
	case []string:
		for _, name := range x {
			if strings.TrimSpace(name) != "" {
				names = append(names, strings.TrimSpace(name))
			}
		}
	case map[string]any:
		for name := range x {
			if strings.TrimSpace(name) != "" {
				names = append(names, strings.TrimSpace(name))
			}
		}
	case map[any]any:
		for name := range x {
			if s, ok := name.(string); ok && strings.TrimSpace(s) != "" {
				names = append(names, strings.TrimSpace(s))
			}
		}
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	out := names[:0]
	for _, name := range names {
		if len(out) == 0 || out[len(out)-1] != name {
			out = append(out, name)
		}
	}
	return out
}

// commandSlice normalizes the compose `command:` form which can
// be a string ("bundle exec rails s") or a sequence
// ([bundle, exec, rails, s]). Empty / unset yields nil.
func commandSpec(v any) ([]string, bool) {
	switch x := v.(type) {
	case nil:
		return nil, false
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return nil, false
		}
		return []string{s}, true
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		return out, false
	case []string:
		if len(x) == 0 {
			return nil, false
		}
		return x, false
	}
	return nil, false
}

func commandSlice(v any) []string {
	command, _ := commandSpec(v)
	return command
}

// envKeys pulls only the KEY from a compose `environment:` field.
// Supports:
//
//	map[string]string   ("VAR": "value")
//	map[string]any      ("VAR": "value" or number)
//	[]string            ("VAR" or "VAR=value")
//	nil
//
// Values are intentionally dropped — §11 forbids logging secret
// values. A warning fires for list-form entries that lack "="
// (the list form is the conventional place to declare a secret
// ref).
func envKeys(v any) []string {
	switch x := v.(type) {
	case nil:
		return nil
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return keys
	case map[any]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			if ks, ok := k.(string); ok {
				keys = append(keys, ks)
			}
		}
		sort.Strings(keys)
		return keys
	case []any:
		keys := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				keys = append(keys, envKeyFromEntry(s))
			}
		}
		if len(keys) == 0 {
			return nil
		}
		sort.Strings(keys)
		return keys
	case []string:
		keys := make([]string, 0, len(x))
		for _, s := range x {
			keys = append(keys, envKeyFromEntry(s))
		}
		if len(keys) == 0 {
			return nil
		}
		sort.Strings(keys)
		return keys
	}
	return nil
}

func envKeyFromEntry(s string) string {
	if i := strings.Index(s, "="); i >= 0 {
		return s[:i]
	}
	return s
}

// parsePorts normalizes compose `ports:` which is a heterogeneous
// list:
//
//	"8080:80"                          — published 8080, container 80 → 8080
//	"8080"                             — published == container → 8080
//	"127.0.0.1:8080:80"                — host:published:container → 8080
//	"8080-8090:80"                     — published range, container 80 → not supported, drop
//	8080                               — YAML int form
//	{published: 8080, target: 80}      — long form → 8080
//
// We keep the PUBLISHED port so the customer's URL contract
// matches the confirm table.
func parsePorts(items []any) []int {
	if len(items) == 0 {
		return nil
	}
	var out []int
	for _, it := range items {
		switch x := it.(type) {
		case string:
			s := strings.TrimSpace(x)
			// A bracketed IPv6 host ("[::1]:8080:80") would split into
			// too many parts; composePortsLoopbackOnly reads the address.
			if strings.HasPrefix(s, "[") {
				if end := strings.Index(s, "]:"); end > 0 {
					s = s[end+2:]
				}
			}
			// Strip a "hostip:" prefix if present. We don't track
			// the binding address; only the published port.
			if i := strings.Index(s, ":"); i >= 0 {
				// Could be:
				//   "8080:80"               (2 parts)
				//   "127.0.0.1:8080:80"     (3 parts)
				//   "8080-8090:80"          (range — unsupported, drop silently)
				//   "8080"                  (1 part — same as container)
				parts := strings.Split(s, ":")
				switch len(parts) {
				case 1:
					// host == container
					n, err := strconv.Atoi(parts[0])
					if err == nil {
						out = append(out, n)
					}
				case 2:
					// "host:container" or "published:container"
					// Take the published.
					if strings.Contains(parts[0], "-") {
						break // range form, drop
					}
					n, err := strconv.Atoi(parts[0])
					if err == nil {
						out = append(out, n)
					}
				case 3:
					// "host_ip:published:container" — parts[1]
					if strings.Contains(parts[1], "-") {
						break
					}
					n, err := strconv.Atoi(parts[1])
					if err == nil {
						out = append(out, n)
					}
				}
			} else {
				n, err := strconv.Atoi(s)
				if err == nil {
					out = append(out, n)
				}
			}
		case int:
			out = append(out, x)
		case float64:
			out = append(out, int(x))
		case map[string]any:
			if p, ok := x["published"]; ok {
				out = append(out, intOf(p))
			} else if t, ok := x["target"]; ok {
				out = append(out, intOf(t))
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Ints(out)
	return out
}

// Image services listen on the container target, not the Compose host bind.
// Keep declaration order so the first published TCP target is the main port.
func parseImagePorts(items []any) []int {
	var out []int
	seen := map[int]bool{}
	for _, item := range items {
		var port int
		switch value := item.(type) {
		case string:
			text, protocol, _ := strings.Cut(strings.TrimSpace(value), "/")
			if protocol != "" && !strings.EqualFold(protocol, "tcp") {
				continue
			}
			if colon := strings.LastIndexByte(text, ':'); colon >= 0 {
				text = text[colon+1:]
			}
			port = intOf(text)
		case map[string]any:
			protocol, _ := value["protocol"].(string)
			if protocol != "" && !strings.EqualFold(protocol, "tcp") {
				continue
			}
			port = intOf(value["target"])
		default:
			port = intOf(value)
		}
		if port > 0 && port <= 65535 && !seen[port] {
			out = append(out, port)
			seen[port] = true
		}
	}
	return out
}

func intOf(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}

// parseExpose turns compose `expose:` into internal TCP listeners (ADR-576):
// reachable by same-account services at the app's private service address,
// never published. Accepted forms are 6379, "6379" and "6379/tcp". Ranges and
// UDP entries are dropped with a warning; the internal service mesh carries
// TCP only. nil means the service has no expose: key, so reconcile leaves the
// app's internal listeners alone; an empty slice declares none.
func parseExpose(items []any) ([]api.WorkloadPort, []string) {
	if items == nil {
		return nil, nil
	}
	out := make([]api.WorkloadPort, 0, len(items))
	var warnings []string
	seen := make(map[int]struct{}, len(items))
	for _, item := range items {
		raw := strings.TrimSpace(fmt.Sprint(item))
		portText, protocol, _ := strings.Cut(raw, "/")
		if protocol != "" && !strings.EqualFold(protocol, "tcp") {
			warnings = append(warnings, fmt.Sprintf("expose %q dropped: only TCP listeners are reachable between services", raw))
			continue
		}
		port, err := strconv.Atoi(strings.TrimSpace(portText))
		if err != nil || port < 1 || port > 65535 {
			warnings = append(warnings, fmt.Sprintf("expose %q dropped: want a single port such as 6379 or \"6379/tcp\"", raw))
			continue
		}
		if _, dup := seen[port]; dup {
			continue
		}
		if len(out) == api.WorkloadPortCapMax {
			warnings = append(warnings, fmt.Sprintf("expose %q dropped: at most %d listeners per service", raw, api.WorkloadPortCapMax))
			continue
		}
		seen[port] = struct{}{}
		out = append(out, api.WorkloadPort{Port: port, Protocol: api.WorkloadPortTCP, Internal: true})
	}
	return out, warnings
}
