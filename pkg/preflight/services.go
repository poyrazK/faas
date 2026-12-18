package preflight

import (
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/reposcan"
)

// A repository is often several services, or one kept below the root:
// fastapi/full-stack-fastapi-template has a bun workspace package.json at the
// root, its API in backend/ (built by compose.yml), Postgres, and a Traefik
// proxy holding the Docker socket. Reading only the root called it a Node app
// with no start command that needs the Docker socket. The project scan
// (reposcan) already decomposes such a repository for deploys, so preflight
// asks it for the services and answers for each.

// proxyImages are reverse-proxy images (basenames) whose job Gregale's edge
// does: routing, TLS and discovery through the Docker socket. They are not
// deployed, so what they need does not count against the repository.
var proxyImages = map[string]bool{
	"traefik":                           true,
	"nginx-proxy":                       true,
	"caddy-docker-proxy":                true,
	"docker-gen":                        true,
	"acme-companion":                    true,
	"letsencrypt-nginx-proxy-companion": true,
}

// assessServices returns per-service verdicts, or nil when the repository is
// one service at its root (the root verdict already answers it) or the scan
// cannot read it.
func assessServices(fsys fs.FS) []Service {
	scan, err := reposcan.Scan(fsys)
	if err != nil || len(scan.Workloads)+len(scan.Managed) == 0 {
		return nil
	}
	if len(scan.Managed) == 0 && len(scan.Workloads) == 1 && atRoot(scan.Workloads[0]) {
		return nil
	}
	compose := composeServiceFindings(fsys)
	services := make([]Service, 0, len(scan.Workloads)+len(scan.Managed))
	for _, w := range scan.Workloads {
		services = append(services, assessWorkload(fsys, w, compose[w.Name]))
	}
	for _, m := range scan.Managed {
		services = append(services, assessDatastore(m))
	}
	return services
}

// atRoot reports a workload that builds the repository root with its root
// Dockerfile, if any: exactly what the root verdict describes.
func atRoot(w reposcan.Workload) bool {
	return w.Image == "" && cleanDir(w.RootDir) == "" && (w.Dockerfile == "" || path.Clean(w.Dockerfile) == "Dockerfile") &&
		w.DockerfileBuild.InlineDockerfile() == ""
}

func assessWorkload(fsys fs.FS, w reposcan.Workload, compose []Finding) Service {
	if w.Image != "" {
		return assessImage(w, compose)
	}
	service := Service{Name: w.Name, Kind: api.PreflightServiceBuild, Source: w.Source, Level: LevelGreen}
	profile, dir, dockerfile := buildProfile(fsys, w)
	inline := w.DockerfileBuild.InlineDockerfile()
	if dockerfile == "" && profile.Family == "docker" && inline == "" {
		// Inference built the directory's own Dockerfile.
		dockerfile = path.Join(dir, "Dockerfile")
	}
	service.Path = dir
	verdict := Evaluate(profile)
	service.Profile = verdict.Profile
	if dockerfile != "" {
		service.Profile.DockerfilePath = dockerfile
	}
	service.Findings = prefixSources(verdict.Findings, dir)
	if finding, ok := serviceNodeEntryFinding(fsys, dir, profile); ok {
		service.Findings = append(service.Findings, finding)
	}
	if dockerfile != "" {
		service.Findings = append(service.Findings, scanDockerfile(fsys, dockerfile)...)
	}
	if inline != "" {
		service.Findings = append(service.Findings, scanDockerfileBody(inline, w.Source+" (build.dockerfile_inline)")...)
	}
	service.Findings = append(service.Findings, compose...)
	for _, f := range service.Findings {
		service.Level = worst(service.Level, f.Level)
	}
	return service
}

// serviceNodeEntryFinding runs the library check (nodeEntryFinding) on a Node
// service below or at the root, with sources made repository-relative.
func serviceNodeEntryFinding(fsys fs.FS, dir string, profile frameworkprofile.Profile) (Finding, bool) {
	if profile.Family != "node" {
		return Finding{}, false
	}
	sub := fsys
	if dir != "" {
		var err error
		if sub, err = fs.Sub(fsys, dir); err != nil {
			return Finding{}, false
		}
	}
	finding, ok := nodeEntryFinding(sub, profile)
	if !ok {
		return Finding{}, false
	}
	finding.Sources = joinSources(dir, finding.Sources)
	return finding, true
}

// buildProfile infers a built service's run contract from the directory it
// builds from. A Dockerfile named Dockerfile is read from its own directory,
// where inference finds it; any other name gets a container profile that
// names it. It returns the profile, the service directory and the Dockerfile
// path ("" for none), both repository-relative.
func buildProfile(fsys fs.FS, w reposcan.Workload) (frameworkprofile.Profile, string, string) {
	root := cleanDir(w.RootDir)
	if w.DockerfileBuild.InlineDockerfile() != "" {
		// An inline Dockerfile builds with Docker whatever the directory
		// holds (ADR-20261207190000).
		return frameworkprofile.Profile{
			Version: frameworkprofile.Version, Framework: "docker", Family: "docker", HealthPath: "/healthz",
		}, root, ""
	}
	dockerfile := ""
	dir := root
	if w.Dockerfile != "" {
		dockerfile = path.Clean(path.Join(root, w.Dockerfile))
		dir = cleanDir(path.Dir(dockerfile))
		if path.Base(dockerfile) != "Dockerfile" {
			return frameworkprofile.Profile{
				Version: frameworkprofile.Version, Framework: "docker", Family: "docker",
				DockerfilePath: dockerfile, HealthPath: "/healthz",
			}, dir, dockerfile
		}
	}
	sub := fsys
	if dir != "" {
		var err error
		if sub, err = fs.Sub(fsys, dir); err != nil {
			return frameworkprofile.Profile{Version: frameworkprofile.Version, Framework: "unknown"}, dir, dockerfile
		}
	}
	profile, err := frameworkprofile.Analyze(sub)
	if err != nil {
		profile = frameworkprofile.Profile{Version: frameworkprofile.Version, Framework: "unknown"}
	}
	return profile, dir, dockerfile
}

func assessImage(w reposcan.Workload, compose []Finding) Service {
	image := w.Image
	service := Service{
		Name: w.Name, Source: w.Source, Level: LevelGreen,
		Profile: api.PreflightProfile{Version: frameworkprofile.Version, Framework: "image"},
	}
	if proxyImages[imageBasename(image)] {
		service.Kind = api.PreflightServiceProxy
		service.Findings = []Finding{{
			Code:   "edge_replaces_proxy",
			Level:  LevelGreen,
			Title:  "Not needed on Gregale",
			Detail: fmt.Sprintf("%s runs %s, a reverse proxy. Gregale's edge routes traffic to each app and terminates TLS, so this service is not deployed and what it needs (such as the Docker socket) does not apply.", w.Name, image),
		}}
		return service
	}
	service.Kind = api.PreflightServiceImage
	service.Findings = append([]Finding{{
		Code:   "published_image",
		Level:  LevelGreen,
		Title:  "Runs a published image",
		Detail: fmt.Sprintf("%s deploys %s as it is. It must answer HTTP on the port it listens on.", w.Name, image),
		Remedy: "Deploy it with `gregale deploy --image` pinned to a digest.",
	}}, compose...)
	for _, f := range service.Findings {
		service.Level = worst(service.Level, f.Level)
	}
	return service
}

// assessDatastore answers a database or broker the repository runs as a
// container. Gregale does not run those as services: Postgres and Redis have
// managed equivalents, anything else needs a hosted one.
func assessDatastore(m reposcan.Managed) Service {
	service := Service{
		Name: m.Name, Kind: api.PreflightServiceDatastore, Source: m.Source, Level: LevelGreen,
		Profile: api.PreflightProfile{Version: frameworkprofile.Version, Framework: m.Kind},
	}
	switch m.Kind {
	case "postgres", "postgis":
		service.Findings = []Finding{{
			Code: "managed_postgres", Level: LevelGreen, Title: "Use managed PostgreSQL",
			Detail: fmt.Sprintf("%s runs PostgreSQL in a container. On Gregale, bind a managed PostgreSQL database instead; the app reads its URL from %s.", m.Name, m.EnvHint),
			Remedy: "Create one with `gregale postgres create` and bind it to the app.",
		}}
	case "redis", "valkey":
		service.Findings = []Finding{{
			Code: "managed_redis", Level: LevelGreen, Title: "Use managed Redis",
			Detail: fmt.Sprintf("%s runs %s in a container. On Gregale, bind managed Redis instead; the app reads its URL from %s.", m.Name, m.Kind, m.EnvHint),
		}}
	default:
		service.Level = LevelAmber
		service.Findings = []Finding{{
			Code: "hosted_datastore", Level: LevelAmber, Title: "Needs a hosted " + m.Kind,
			Detail: fmt.Sprintf("%s runs %s in a container. Gregale does not run datastores as services, and has no managed %s.", m.Name, m.Kind, m.Kind),
			Remedy: fmt.Sprintf("Point %s at a hosted %s.", m.EnvHint, m.Kind),
		}}
	}
	return service
}

// scanDockerfile applies the Dockerfile disqualifiers to one service's
// Dockerfile.
func scanDockerfile(fsys fs.FS, name string) []Finding {
	return scanDockerfileBody(readServiceFile(fsys, name), name)
}

// scanDockerfileBody applies the Dockerfile contract rules to body, citing
// source.
func scanDockerfileBody(body, name string) []Finding {
	if body == "" {
		return nil
	}
	var findings []Finding
	for _, rule := range contractRules {
		if !slices.Contains(rule.files, "Dockerfile") || !rule.pattern.MatchString(body) {
			continue
		}
		findings = append(findings, ruleFinding(rule, []string{name}))
	}
	return findings
}

// composeServiceFindings applies the Compose disqualifiers per service, so a
// proxy's Docker socket is not charged to the API next to it. It reads the
// Compose model the scan deploys from (reposcan.ResolvedCompose: the first
// compose file present, its automatic override, extends and include), so a
// setting in an override counts and a stale second compose file does not.
// Keys are service names.
func composeServiceFindings(fsys fs.FS) map[string][]Finding {
	type service struct {
		Privileged  any   `yaml:"privileged"`
		NetworkMode any   `yaml:"network_mode"`
		Volumes     []any `yaml:"volumes"`
	}
	type services struct {
		Services map[string]service `yaml:"services"`
	}
	found := map[string][]Finding{}
	body, src, err := reposcan.ResolvedCompose(fsys)
	if err != nil || body == nil {
		return found
	}
	var doc services
	if yaml.Unmarshal(body, &doc) != nil {
		return found
	}
	if len(doc.Services) == 0 {
		// The wrapped form reposcan also accepts: services under `compose:`.
		var wrapped struct {
			Compose services `yaml:"compose"`
		}
		if yaml.Unmarshal(body, &wrapped) != nil {
			return found
		}
		doc = wrapped.Compose
	}
	names := make([]string, 0, len(doc.Services))
	for name := range doc.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		s := doc.Services[name]
		source := []string{src + ": " + name}
		if strings.EqualFold(fmt.Sprint(s.Privileged), "true") {
			found[name] = append(found[name], ruleFinding(ruleNamed("privileged_mode"), source))
		}
		if strings.EqualFold(fmt.Sprint(s.NetworkMode), "host") {
			found[name] = append(found[name], ruleFinding(ruleNamed("host_networking"), source))
		}
		for _, volume := range s.Volumes {
			if strings.Contains(fmt.Sprint(volume), "/var/run/docker.sock") {
				found[name] = append(found[name], ruleFinding(ruleNamed("docker_socket"), source))
				break
			}
		}
	}
	return found
}

func ruleNamed(code string) contractRule {
	for _, rule := range contractRules {
		if rule.code == code {
			return rule
		}
	}
	panic("preflight: no contract rule " + code)
}

func ruleFinding(rule contractRule, sources []string) Finding {
	return Finding{Code: rule.code, Level: LevelRed, Title: rule.title, Detail: rule.detail, Remedy: rule.remedy, Sources: sources}
}

// prefixSources makes a service's finding sources repository-relative.
func prefixSources(findings []Finding, dir string) []Finding {
	if dir == "" {
		return findings
	}
	out := make([]Finding, 0, len(findings))
	for _, f := range findings {
		f.Sources = joinSources(dir, f.Sources)
		out = append(out, f)
	}
	return out
}

// joinSources makes sources read in a service's directory repository-relative.
func joinSources(dir string, sources []string) []string {
	if dir == "" {
		return sources
	}
	out := make([]string, 0, len(sources))
	for _, s := range sources {
		out = append(out, path.Join(dir, s))
	}
	return out
}

func cleanDir(dir string) string {
	dir = path.Clean(strings.TrimSpace(dir))
	if dir == "." || dir == "/" {
		return ""
	}
	return strings.TrimPrefix(dir, "./")
}

// imageBasename is an image reference's name without registry, namespace,
// tag or digest: docker.io/library/traefik:v3.7 is traefik.
func imageBasename(image string) string {
	image, _, _ = strings.Cut(strings.TrimSpace(image), "@")
	if slash := strings.LastIndex(image, "/"); slash >= 0 {
		image = image[slash+1:]
	}
	image, _, _ = strings.Cut(image, ":")
	return strings.ToLower(image)
}

// readServiceFile reads one file within the scanner's per-file budget; a
// missing, unreadable or oversized file reads as empty.
func readServiceFile(fsys fs.FS, name string) string {
	data, err := fs.ReadFile(fsys, name)
	if err != nil || len(data) > maxContractFileBytes {
		return ""
	}
	return string(data)
}
