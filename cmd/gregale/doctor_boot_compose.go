package main

// `gregale doctor --boot` in a Compose directory, and
// `gregale deploy --local-images --boot`, boot the whole project with local
// Docker before anything reaches Gregale (ADR-20261201213731). The project's
// datastores run as throwaway containers on a private network, every service
// Gregale would deploy runs as the platform would start it, and each gets the
// single-image boot checks (doctor_boot.go). Everything is removed afterwards.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectsetup"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/reposcan"
)

// doctorBootDatastoreTimeout bounds the wait for one throwaway datastore to
// become healthy (or, without a healthcheck, to keep running).
var doctorBootDatastoreTimeout = 90 * time.Second

// doctorBootLabel marks every container and network a boot creates.
const doctorBootLabel = "dev.gregale.doctor=boot"

// composeBootConfig is the part of `docker compose config --format json` the
// project boot reads: values are resolved, env_file entries merged in.
type composeBootConfig struct {
	Name     string                        `json:"name"`
	Services map[string]composeBootService `json:"services"`
}

type composeBootService struct {
	Image       string             `json:"image"`
	Build       *composeBootBuild  `json:"build"`
	Environment map[string]*string `json:"environment"`
	// Entrypoint is nil when the service keeps the image's.
	Entrypoint  []string           `json:"entrypoint"`
	Command     []string           `json:"command"`
	User        string             `json:"user"`
	WorkingDir  string             `json:"working_dir"`
	Healthcheck *composeBootHealth `json:"healthcheck"`
}

type composeBootBuild struct {
	Context          string `json:"context"`
	Dockerfile       string `json:"dockerfile"`
	DockerfileInline string `json:"dockerfile_inline"`
}

type composeBootHealth struct {
	Test        []string `json:"test"`
	Timeout     string   `json:"timeout"`
	StartPeriod string   `json:"start_period"`
	Disable     bool     `json:"disable"`
}

// composeBootFlags is what doctor or deploy asks of a project boot.
type composeBootFlags struct {
	dir           string
	only, exclude []string
	// envFile holds values for the boot only (docker env-file format); they
	// override the Compose values.
	envFile string
	// ramMB overrides the memory of services without a Compose limit.
	ramMB int
	// deploy is set under `deploy --local-images --boot`, which has already
	// built the services.
	deploy bool
}

// composeBootDatastore is a Compose datastore service run as a throwaway.
type composeBootDatastore struct {
	service, kind, hint, image string
	env                        map[string]string
	entrypoint, command        []string
	health                     *composeBootHealth
}

// composeBootApp is a service Gregale would deploy, booted from image.
type composeBootApp struct {
	workload reposcan.Workload
	service  composeBootService
	image    string
	build    bool
}

type composeBootPlan struct {
	datastores []composeBootDatastore
	// apps are in depends_on order: a service after the ones it depends on.
	apps    []composeBootApp
	skipped []doctorCheck
}

// composeBootService looks name up case-insensitively, as Compose names are
// matched elsewhere.
func (c composeBootConfig) service(name string) (string, composeBootService, bool) {
	if svc, ok := c.Services[name]; ok {
		return name, svc, true
	}
	for key, svc := range c.Services {
		if strings.EqualFold(key, name) {
			return key, svc, true
		}
	}
	return "", composeBootService{}, false
}

// planComposeBoot selects what boots: every datastore the scan found, and
// every selected workload that has a Dockerfile or an image. A workload
// Gregale builds from source is skipped with a note.
func planComposeBoot(cfg composeBootConfig, scan reposcan.Result, only, exclude []string) composeBootPlan {
	var plan composeBootPlan
	for _, m := range scan.Managed {
		name, svc, ok := cfg.service(m.Name)
		if !ok || svc.Image == "" {
			continue
		}
		plan.datastores = append(plan.datastores, composeBootDatastore{
			service: name, kind: m.Kind, hint: m.EnvHint, image: svc.Image,
			env: composeBootEnvValues(svc.Environment), entrypoint: svc.Entrypoint, command: svc.Command, health: svc.Healthcheck,
		})
	}
	for _, w := range scan.Workloads {
		if !composeServiceSelected(w.Name, only, exclude) {
			continue
		}
		name, svc, ok := cfg.service(w.Name)
		switch {
		case ok && svc.Build != nil && composeBootHasDockerfile(*svc.Build):
			image := svc.Image
			if image == "" {
				image = cfg.Name + "-" + name // Compose's name for a built image
			}
			plan.apps = append(plan.apps, composeBootApp{workload: w, service: svc, image: image, build: true})
		case ok && svc.Build == nil && svc.Image != "":
			plan.apps = append(plan.apps, composeBootApp{workload: w, service: svc, image: svc.Image})
		default:
			plan.skipped = append(plan.skipped, doctorCheck{Name: "boot-start", Service: w.Name, Status: "skipped",
				Reason: "Gregale builds this service from source (no Dockerfile or image), so it is not checked locally."})
		}
	}
	plan.apps = composeBootOrder(plan.apps)
	return plan
}

// composeBootHasDockerfile reports whether a build: has a Dockerfile to
// build; without one, Gregale builds the service from source.
func composeBootHasDockerfile(b composeBootBuild) bool {
	if b.DockerfileInline != "" {
		return true
	}
	file := b.Dockerfile
	if file == "" {
		file = "Dockerfile"
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(b.Context, file)
	}
	info, err := os.Stat(file)
	return err == nil && info.Mode().IsRegular()
}

// composeBootOrder sorts apps so each comes after the apps it depends on,
// by name otherwise. A cycle keeps the remaining apps in name order.
func composeBootOrder(apps []composeBootApp) []composeBootApp {
	sort.SliceStable(apps, func(i, j int) bool { return apps[i].workload.Name < apps[j].workload.Name })
	placed := map[string]bool{}
	in := map[string]bool{}
	for _, a := range apps {
		in[strings.ToLower(a.workload.Name)] = true
	}
	var out []composeBootApp
	for len(out) < len(apps) {
		progressed := false
		for _, a := range apps {
			name := strings.ToLower(a.workload.Name)
			if placed[name] {
				continue
			}
			ready := true
			for _, dep := range a.workload.DependsOn {
				dep = strings.ToLower(strings.TrimSpace(dep))
				if in[dep] && !placed[dep] && dep != name {
					ready = false
					break
				}
			}
			if ready {
				out = append(out, a)
				placed[name] = true
				progressed = true
			}
		}
		if !progressed {
			for _, a := range apps {
				if !placed[strings.ToLower(a.workload.Name)] {
					out = append(out, a)
					placed[strings.ToLower(a.workload.Name)] = true
				}
			}
		}
	}
	return out
}

// composeBootEnvValues keeps the entries that have a value; Compose leaves an
// entry nil when it names a host variable that is not set.
func composeBootEnvValues(env map[string]*string) map[string]string {
	out := make(map[string]string, len(env))
	for key, value := range env {
		if value != nil {
			out[key] = *value
		}
	}
	return out
}

// composeBootDatastoreURL is the URL a consumer that names a datastore only
// through its conventional key (DATABASE_URL with depends_on: [db]) gets
// locally, built from the datastore's own Compose environment. Kinds Gregale
// does not provision this way return "".
func composeBootDatastoreURL(d composeBootDatastore) string {
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := d.env[k]; v != "" {
				return v
			}
		}
		return ""
	}
	host := d.service
	switch d.kind {
	case "postgres", "postgis":
		user := first("POSTGRES_USER")
		if user == "" {
			user = "postgres"
		}
		db := first("POSTGRES_DB")
		if db == "" {
			db = user
		}
		u := url.URL{Scheme: "postgres", Host: host + ":5432", Path: "/" + db, RawQuery: "sslmode=disable"}
		u.User = composeBootUserinfo(user, first("POSTGRES_PASSWORD"))
		return u.String()
	case "mysql", "mariadb":
		user, pass := first("MYSQL_USER", "MARIADB_USER"), first("MYSQL_PASSWORD", "MARIADB_PASSWORD")
		if user == "" {
			user, pass = "root", first("MYSQL_ROOT_PASSWORD", "MARIADB_ROOT_PASSWORD")
		}
		u := url.URL{Scheme: "mysql", Host: host + ":3306", Path: "/" + first("MYSQL_DATABASE", "MARIADB_DATABASE")}
		u.User = composeBootUserinfo(user, pass)
		return u.String()
	case "redis", "valkey":
		return "redis://" + host + ":6379"
	}
	return ""
}

func composeBootUserinfo(user, pass string) *url.Userinfo {
	if pass == "" {
		return url.User(user)
	}
	return url.UserPassword(user, pass)
}

// composeBootInputs is what a service's env is assembled from.
type composeBootInputs struct {
	plan       composeBootPlan
	scan       reposcan.Result
	composeEnv reposcan.ComposeEnv
	// ports are the booted services' serving ports, by lower-cased name.
	ports map[string]int
	// override are the boot env file's KEY=VALUE pairs.
	override []string
}

// composeBootEnv assembles a service's env, lowest precedence first: its
// Compose environment less the keys Gregale provides; a URL to each local
// datastore it uses through the conventional key only; a
// GREGALE_SERVICE_<NAME>_URL and _HOST for each booted service it depends on,
// at that service's own port (Gregale's service proxy, port 10081, is not
// reproduced); the boot env file. PORT is set by the run itself. managed are
// the keys a datastore supplies, which Gregale provides too.
func composeBootEnv(app composeBootApp, in composeBootInputs) (env map[string]string, managed map[string]bool) {
	env = map[string]string{}
	for key, value := range composeBootEnvValues(app.service.Environment) {
		if !projectsetup.PlatformProvidedEnvKey(key) {
			env[key] = value
		}
	}
	managed = map[string]bool{}
	for _, d := range in.plan.datastores {
		for _, c := range projectsetup.ManagedConsumers(in.composeEnv, in.scan.Workloads, d.service, d.hint) {
			if !strings.EqualFold(c.Workload, app.workload.Name) {
				continue
			}
			managed[c.EnvKey] = true
			if _, set := env[c.EnvKey]; !set {
				if u := composeBootDatastoreURL(d); u != "" {
					env[c.EnvKey] = u
				}
			}
		}
	}
	for _, dep := range app.workload.DependsOn {
		port, ok := in.ports[strings.ToLower(strings.TrimSpace(dep))]
		if !ok {
			continue
		}
		host := api.ServiceDNSName(dep) + ".svc.gregale"
		env[api.ServiceBindingEnvKey(dep)] = "http://" + host + ":" + strconv.Itoa(port)
		env[api.ServiceBindingHostEnvKey(dep)] = host
	}
	for _, kv := range in.override {
		key, value, _ := strings.Cut(kv, "=")
		if key != "PORT" {
			env[key] = value
		}
	}
	return env, managed
}

// composeBootEnvCheck warns about the Compose values the boot used that
// Gregale will not import, so a project that boots only because of local
// values says so. Datastore keys and sibling addresses Gregale provides.
func composeBootEnvCheck(app composeBootApp, in composeBootInputs, managed map[string]bool) *doctorCheck {
	callable := make([]string, 0, len(in.plan.apps))
	for _, a := range in.plan.apps {
		callable = append(callable, strings.ToLower(a.workload.Name))
	}
	limits, _ := api.LimitsFor(api.PlanScale)
	imported := projectsetup.PlanEnvImport(in.composeEnv, app.workload.Name, callable, limits, false).Values
	var missing []string
	for key := range composeBootEnvValues(app.service.Environment) {
		if _, ok := imported[key]; ok || managed[key] || projectsetup.PlatformProvidedEnvKey(key) {
			continue
		}
		missing = append(missing, key)
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	return &doctorCheck{Name: "boot-env", Service: app.workload.Name, Status: "warn", Code: "boot_env_not_imported",
		Hint: "The boot used these Compose values, which Gregale does not import: " + strings.Join(missing, ", ") + ".",
		Fix:  "Set them on the app with `gregale env set --app <app> KEY=VALUE`, or import plain environment: values with `x-gregale-env-import: true` (env_file values and secrets are never imported)."}
}

// readDockerEnvFile reads a docker env-file: KEY=VALUE lines, # comments, and
// a bare KEY taken from this process's environment when it is set.
func readDockerEnvFile(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	f, err := openCustomerFile(path)
	if err != nil {
		return nil, fmt.Errorf("read env file: %w", err)
	}
	defer func() { _ = f.Close() }()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimLeft(sc.Text(), " \t")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, hasValue := strings.Cut(line, "=")
		if key == "" {
			return nil, fmt.Errorf("read env file %s: a line has no variable name", path)
		}
		if !hasValue {
			v, ok := os.LookupEnv(key)
			if !ok {
				continue
			}
			value = v
		}
		out = append(out, key+"="+value)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read env file: %w", err)
	}
	return out, nil
}

// composeBootEnvPairs is env as sorted KEY=VALUE pairs.
func composeBootEnvPairs(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for key, value := range env {
		out = append(out, key+"="+value)
	}
	sort.Strings(out)
	return out
}

// composeBootHealthcheck is the HEALTHCHECK Docker runs for a service: the
// image's, with the Compose healthcheck's test and timing over it; nil when
// none is enabled.
func composeBootHealthcheck(image *api.AppManifestHealthcheck, compose *api.ComposeHealthcheck) *api.AppManifestHealthcheck {
	var hc api.AppManifestHealthcheck
	if image != nil {
		hc = *image
	}
	if compose != nil {
		if len(compose.Test) > 0 {
			hc.Test = slices.Clone(compose.Test)
		}
		secs := func(ns int64, cur int) int {
			if ns <= 0 {
				return cur
			}
			return int((time.Duration(ns) + time.Second - 1) / time.Second)
		}
		hc.IntervalS = secs(compose.IntervalNS, hc.IntervalS)
		hc.TimeoutS = secs(compose.TimeoutNS, hc.TimeoutS)
		hc.StartPeriodS = secs(compose.StartPeriodNS, hc.StartPeriodS)
		if compose.Retries > 0 {
			hc.Retries = compose.Retries
		}
	}
	return doctorBootImageHealthcheck(&hc)
}

// composeBootImage is what the boot needs from a service's local image.
type composeBootImage struct {
	port        int
	healthcheck *api.AppManifestHealthcheck
}

// composeBootImageFacts reads the serving port and HEALTHCHECK of a local
// image, as imaged would: the image's single exposed port, else the default.
func composeBootImageFacts(img doctorLocalImage, ok bool) composeBootImage {
	out := composeBootImage{port: api.DefaultAppPort}
	if !ok {
		return out
	}
	cfg := img.Config
	if manifest, err := oci.ManifestFromConfig(oci.Config{Entrypoint: cfg.Entrypoint, Cmd: cfg.Cmd, User: cfg.User, ExposedPorts: cfg.ExposedPorts}); err == nil && manifest.EffectivePort() > 0 {
		out.port = manifest.EffectivePort()
	}
	if hc := cfg.Healthcheck; hc != nil {
		out.healthcheck = &api.AppManifestHealthcheck{Test: hc.Test, IntervalS: hc.IntervalS, TimeoutS: hc.TimeoutS, Retries: hc.Retries, StartPeriodS: hc.StartPeriodS, ImageTiming: hc.ImageTiming}
	}
	return out
}

// composeBootOptions is a service's boot: its image, serving port (the first
// Compose ports: target wins, as on Gregale), memory, readiness probe,
// HEALTHCHECK, mode, process overrides and network identity.
func composeBootOptions(app composeBootApp, img composeBootImage, network string, env []string, memoryMB int, memorySource string, deploy bool) doctorBootOptions {
	w := app.workload
	port := composeBootPort(app, img)
	if w.Resources != nil && w.Resources.MemoryMB > 0 {
		memoryMB, memorySource = w.Resources.MemoryMB, "the Compose memory limit"
	}
	opts := doctorBootOptions{
		image: app.image, port: port, memoryMB: memoryMB, memorySource: memorySource, deploy: deploy,
		mode:             projectBootMode(w),
		imageHealthcheck: composeBootHealthcheck(img.healthcheck, w.ImageHealthcheck),
		service:          w.Name,
		name:             network + "-" + api.ServiceDNSName(w.Name),
		network:          network,
		aliases:          []string{w.Name, api.ServiceDNSName(w.Name) + ".svc.gregale"},
		env:              env,
		entrypoint:       app.service.Entrypoint,
		command:          app.service.Command,
		user:             app.service.User,
		workdir:          app.service.WorkingDir,
	}
	if rc := w.ReadinessCheck; rc != nil && !doctorBootNoListener(opts.mode) {
		if rc.GRPC != nil {
			opts.grpcHealth, opts.grpcService = true, rc.GRPC.Service
		} else {
			opts.healthPath = rc.Path
		}
	}
	return opts
}

// composeBootPort is the port Gregale serves the service on: the first
// Compose ports: target, else the image's (ADR-20261103112845).
func composeBootPort(app composeBootApp, img composeBootImage) int {
	if len(app.workload.Ports) > 0 && app.workload.Ports[0] > 0 {
		return app.workload.Ports[0]
	}
	return img.port
}

// projectBootMode is a workload's execution mode as reconcile sets it for a
// project image: a worker keeps running and a job exits, with no listener.
func projectBootMode(w reposcan.Workload) string {
	switch w.Class {
	case reposcan.ClassWorker:
		return api.ExecutionModeWorker
	case reposcan.ClassJob:
		return api.ExecutionModeJob
	}
	return ""
}

// composeBootError is a project-level failure, before any service ran.
func composeBootError(code, hint, fix string) []doctorCheck {
	return []doctorCheck{{Name: "boot-project", Status: "error", Code: code, Hint: hint, Fix: fix}}
}

// runComposeBootChecks boots the project in flags.dir and returns the
// boot-* checks of every datastore and service. Every container and the
// network are removed before it returns.
func runComposeBootChecks(ctx context.Context, flags composeBootFlags) []doctorCheck {
	docker, err := newDoctorDocker()
	if err != nil {
		return []doctorCheck{doctorBootDockerMissing(err)}
	}
	cfg, scan, composeEnv, err := loadComposeBoot(ctx, docker, flags.dir)
	if err != nil {
		return composeBootError("boot_compose_unreadable", err.Error(), "Check that `docker compose config` succeeds in this directory.")
	}
	plan := planComposeBoot(cfg, scan, flags.only, flags.exclude)
	if len(plan.apps) == 0 {
		return append(plan.skipped, doctorCheck{Name: "boot-project", Status: "warn", Code: "boot_nothing_to_boot", Hint: "No service has a Dockerfile or an image to boot locally."})
	}
	override, err := readDockerEnvFile(flags.envFile)
	if err != nil {
		return composeBootError("boot_env_file_unreadable", err.Error(), "Pass a readable KEY=VALUE file.")
	}
	if !flags.deploy {
		if err := buildComposeBoot(ctx, flags.dir, cfg, plan); err != nil {
			return composeBootError("boot_build_failed", err.Error(), "Fix the build (`docker compose build`), then run the boot again.")
		}
	}
	network := strings.Replace(doctorBootContainerName(), "gregale-doctor-", "gregale-boot-", 1)
	if _, err := docker.run(ctx, "network", "create", "--label", doctorBootLabel, network); err != nil {
		return composeBootError("boot_network_failed", err.Error(), "Check that Docker is running.")
	}
	var containers []string
	defer func() {
		for _, name := range containers {
			docker.remove(ctx, name)
		}
		rmCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_, _ = docker.run(rmCtx, "network", "rm", network)
	}()
	var checks []doctorCheck
	for _, d := range plan.datastores {
		name := network + "-" + api.ServiceDNSName(d.service)
		containers = append(containers, name)
		checks = append(checks, startComposeDatastore(ctx, docker, network, name, d))
	}
	boots, started := startComposeApps(ctx, docker, flags, plan, scan, composeEnv, network, override)
	for _, b := range boots {
		containers = append(containers, b.boot.name)
	}
	checks = append(checks, started...)
	return append(append(checks, checkComposeApps(ctx, boots)...), plan.skipped...)
}

// loadComposeBoot reads the resolved Compose config, the project scan and the
// Compose environment as Gregale reads them.
func loadComposeBoot(ctx context.Context, docker doctorDocker, dir string) (composeBootConfig, reposcan.Result, reposcan.ComposeEnv, error) {
	var cfg composeBootConfig
	file := composeFileIn(dir)
	if file == "" {
		return cfg, reposcan.Result{}, reposcan.ComposeEnv{}, fmt.Errorf("no Compose file (%s) in %s", strings.Join(composeFileNames, ", "), dir)
	}
	raw, err := docker.run(ctx, "compose", "-f", filepath.Join(dir, file), "config", "--format", "json")
	if err != nil {
		return cfg, reposcan.Result{}, reposcan.ComposeEnv{}, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, reposcan.Result{}, reposcan.ComposeEnv{}, fmt.Errorf("read docker compose config: %w", err)
	}
	scan, err := reposcan.Scan(os.DirFS(dir))
	if err != nil {
		return cfg, scan, reposcan.ComposeEnv{}, fmt.Errorf("scan project: %w", err)
	}
	composeEnv, err := reposcan.ReadComposeEnv(os.DirFS(dir))
	if err != nil {
		return cfg, scan, composeEnv, fmt.Errorf("read Compose environment: %w", err)
	}
	return cfg, scan, composeEnv, nil
}

// buildComposeBoot builds the services that build, for linux/amd64.
func buildComposeBoot(ctx context.Context, dir string, cfg composeBootConfig, plan composeBootPlan) error {
	var build []string
	for _, app := range plan.apps {
		if app.build {
			if name, _, ok := cfg.service(app.workload.Name); ok {
				build = append(build, name)
			}
		}
	}
	if len(build) == 0 {
		return nil
	}
	if !jsonOutput {
		PrintProgress(osStderr, "building %s with docker compose", strings.Join(build, ", "))
	}
	_, err := runDockerEnv(ctx, dir, composeBuildEnv(), append([]string{"compose", "-f", composeFileIn(dir), "build"}, build...)...)
	return err
}

// startComposeDatastore runs a datastore from its Compose definition with no
// volumes and no published ports, and waits for it.
func startComposeDatastore(ctx context.Context, docker doctorDocker, network, name string, d composeBootDatastore) doctorCheck {
	_, _ = fmt.Fprintf(osStderr, "Starting datastore %s (%s, throwaway)…\n", d.service, d.image)
	runCtx, cancel := context.WithTimeout(ctx, doctorBootRunTimeout)
	_, err := docker.runEnv(runCtx, composeBootEnvPairs(d.env), composeDatastoreRunArgs(network, name, doctorBootLabel, d, nil)...)
	cancel()
	if err != nil {
		return doctorCheck{Name: "boot-datastore", Service: d.service, Status: "error", Code: "boot_datastore_failed", Hint: "Could not start the datastore: " + err.Error()}
	}
	return waitComposeDatastore(ctx, docker, name, d)
}

// composeDatastoreRunArgs is the `docker run` of a datastore from its Compose
// definition on network, reachable there by its service name. extra (volumes,
// published ports) go before the image. Values reach Docker through its
// environment (composeBootEnvPairs), never the command line.
func composeDatastoreRunArgs(network, name, label string, d composeBootDatastore, extra []string) []string {
	args := []string{"run", "--detach", "--name", name, "--label", label, "--network", network, "--network-alias", d.service}
	for _, kv := range composeBootEnvPairs(d.env) {
		key, _, _ := strings.Cut(kv, "=")
		args = append(args, "--env", key)
	}
	args = append(args, composeBootDatastoreHealthArgs(d.health)...)
	args = append(args, extra...)
	if d.entrypoint != nil {
		entry := ""
		if len(d.entrypoint) > 0 {
			entry = d.entrypoint[0]
		}
		args = append(args, "--entrypoint", entry, d.image)
		if len(d.entrypoint) > 1 {
			args = append(args, d.entrypoint[1:]...)
		}
	} else {
		args = append(args, d.image)
	}
	return append(args, d.command...)
}

// composeBootDatastoreHealthArgs runs a Compose healthcheck every second so
// the boot can wait on it; a datastore without one gets none.
func composeBootDatastoreHealthArgs(h *composeBootHealth) []string {
	if h == nil || h.Disable || len(h.Test) == 0 {
		return nil
	}
	var cmd string
	switch h.Test[0] {
	case "NONE":
		return []string{"--no-healthcheck"}
	case "CMD-SHELL":
		cmd = strings.Join(h.Test[1:], " ")
	case "CMD":
		quoted := make([]string, 0, len(h.Test)-1)
		for _, a := range h.Test[1:] {
			quoted = append(quoted, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
		}
		cmd = strings.Join(quoted, " ")
	default:
		cmd = strings.Join(h.Test, " ")
	}
	if strings.TrimSpace(cmd) == "" {
		return nil
	}
	args := []string{"--health-cmd", cmd, "--health-interval", "1s", "--health-retries", strconv.Itoa(int(doctorBootDatastoreTimeout / time.Second))}
	if h.Timeout != "" {
		args = append(args, "--health-timeout", h.Timeout)
	}
	if h.StartPeriod != "" {
		args = append(args, "--health-start-period", h.StartPeriod)
	}
	return args
}

// waitComposeDatastore waits until the datastore is healthy, or, without a
// healthcheck, still running after a second.
func waitComposeDatastore(ctx context.Context, docker doctorDocker, name string, d composeBootDatastore) doctorCheck {
	started := time.Now()
	deadline := started.Add(doctorBootDatastoreTimeout)
	for {
		out, err := docker.run(ctx, "inspect", "--format", "{{.State.Running}} {{.State.ExitCode}} {{if .State.Health}}{{.State.Health.Status}}{{end}}", name)
		if err != nil {
			return doctorCheck{Name: "boot-datastore", Service: d.service, Status: "error", Code: "boot_inspect_failed", Hint: err.Error()}
		}
		fields := strings.Fields(out)
		running := len(fields) > 0 && fields[0] == "true"
		health := ""
		if len(fields) > 2 {
			health = fields[2]
		}
		switch {
		case !running:
			code := "?"
			if len(fields) > 1 {
				code = fields[1]
			}
			c := doctorCheck{Name: "boot-datastore", Service: d.service, Status: "error", Code: "boot_datastore_exited",
				Hint: fmt.Sprintf("The datastore %s exited (code %s) before it was ready.", d.service, code),
				Fix:  "Check its Compose environment (a Postgres image needs POSTGRES_PASSWORD, for example)."}
			c.Output = docker.logTail(ctx, name)
			return c
		case health == "healthy" || (health == "" && time.Since(started) >= time.Second):
			return doctorCheck{Name: "boot-datastore", Service: d.service, Status: "ok", Detail: fmt.Sprintf("%s ready in %s (throwaway, removed after the boot)", d.image, bootSeconds(time.Since(started)))}
		case time.Now().After(deadline):
			c := doctorCheck{Name: "boot-datastore", Service: d.service, Status: "error", Code: "boot_datastore_unhealthy",
				Hint: fmt.Sprintf("The datastore %s was not healthy after %s.", d.service, bootSeconds(doctorBootDatastoreTimeout))}
			c.Output = docker.logTail(ctx, name)
			return c
		}
		select {
		case <-ctx.Done():
			return doctorCheck{Name: "boot-datastore", Service: d.service, Status: "skipped", Reason: "interrupted"}
		case <-time.After(doctorBootPoll):
		}
	}
}

// composeBootStarted is a service whose container started.
type composeBootStarted struct {
	boot doctorBoot
	env  *doctorCheck
}

// startComposeApps starts every service in depends_on order without waiting
// for one to be ready, as Gregale releases them. It returns the started ones
// and the checks of those that did not start.
func startComposeApps(ctx context.Context, docker doctorDocker, flags composeBootFlags, plan composeBootPlan, scan reposcan.Result, composeEnv reposcan.ComposeEnv, network string, override []string) ([]composeBootStarted, []doctorCheck) {
	images := make(map[string]composeBootImage, len(plan.apps))
	ports := map[string]int{}
	for _, app := range plan.apps {
		img, ok := readLocalDockerImage(ctx, app.image)
		if !ok && !app.build {
			if _, err := docker.run(ctx, "pull", "--platform", "linux/amd64", app.image); err == nil {
				img, ok = readLocalDockerImage(ctx, app.image)
			}
		}
		facts := composeBootImageFacts(img, ok)
		images[app.workload.Name] = facts
		if projectBootMode(app.workload) == "" {
			ports[strings.ToLower(app.workload.Name)] = composeBootPort(app, facts)
		}
	}
	memoryMB, memorySource := doctorBootMemory(ctx, &doctorImageFlags{ramMB: flags.ramMB, deploy: flags.deploy}, doctorBootApp{})
	in := composeBootInputs{plan: plan, scan: scan, composeEnv: composeEnv, ports: ports, override: override}
	var started []composeBootStarted
	var failed []doctorCheck
	for _, app := range plan.apps {
		env, managed := composeBootEnv(app, in)
		opts := composeBootOptions(app, images[app.workload.Name], network, composeBootEnvPairs(env), memoryMB, memorySource, flags.deploy)
		b, problem := startDoctorBoot(ctx, docker, opts)
		if problem != nil {
			docker.remove(ctx, b.name)
			problem.Service = app.workload.Name
			failed = append(failed, *problem)
			continue
		}
		started = append(started, composeBootStarted{boot: b, env: composeBootEnvCheck(app, in, managed)})
	}
	return started, failed
}

// checkComposeApps checks every started service at once, so the stay-up
// windows overlap, and returns the checks in start order.
func checkComposeApps(ctx context.Context, boots []composeBootStarted) []doctorCheck {
	results := make([][]doctorCheck, len(boots))
	var wg sync.WaitGroup
	for i, s := range boots {
		wg.Add(1)
		go func() {
			defer wg.Done()
			checks := s.boot.check(ctx)
			if s.env != nil {
				checks = append(checks, *s.env)
			}
			for j := range checks {
				checks[j].Service = s.boot.opts.service
			}
			results[i] = checks
		}()
	}
	wg.Wait()
	var out []doctorCheck
	for _, r := range results {
		out = append(out, r...)
	}
	return out
}

// errComposeBootFlag is a doctor flag a project boot cannot take.
var errComposeBootFlag = errors.New("a Compose project declares readiness probes and execution modes per service; --healthcheck-path, --healthcheck-grpc and --execution-mode apply to --image only")
