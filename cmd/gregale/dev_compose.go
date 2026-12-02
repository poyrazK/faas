package main

// `gregale dev --local` in a Compose project (ADR-20261202123558): every
// service Gregale deploys from a Dockerfile or an image runs as a local
// container on one project network, wired as the Compose boot check wires it
// (doctor_boot_compose.go); services Gregale builds from source run with the
// dev --local app loop; datastores come from the developer session or run
// locally with their data kept in a Docker volume. A build service's source
// change rebuilds and restarts that container only.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectsetup"
	"github.com/onebox-faas/faas/pkg/reposcan"
)

// devComposeLabel marks every container and network a Compose dev run makes.
const devComposeLabel = "dev.gregale.dev=compose"

// devComposeStatePoll is how often running containers are checked for exits.
var devComposeStatePoll = 2 * time.Second

// devComposeFlags is what `dev --local` asks of a Compose project.
type devComposeFlags struct {
	dir string
	// sourcePath and name select the developer session, as for dev --local.
	sourcePath, name string
	// envPath is the --env-file (default dev.env_file); its values win.
	envPath                            string
	port                               int
	offline, reset, noRemote, noReload bool
	out, errOut                        io.Writer
	beforeServe                        func() // test hook: called once everything has started
}

// devComposeApplies reports whether dir holds a Compose project with a
// service Gregale deploys from a Dockerfile or an image. A Compose file of
// datastores only keeps dev --local's single-app behaviour.
func devComposeApplies(dir string) bool {
	services := devComposeServiceNames(dir)
	if len(services) == 0 {
		return false
	}
	scan, err := reposcan.Scan(os.DirFS(dir))
	if err != nil {
		return false
	}
	for _, w := range scan.Workloads {
		// Only Compose services: an app another detector found (a root
		// Dockerfile beside a Compose file of datastores) keeps dev --local's
		// single-app behaviour.
		if !services[strings.ToLower(w.Name)] {
			continue
		}
		if w.Image != "" {
			return true
		}
		file := w.Dockerfile
		if file == "" {
			file = "Dockerfile"
		}
		if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(w.RootDir), filepath.FromSlash(file))); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// devComposeServiceNames are the lower-cased service names of dir's Compose
// file; nil without one.
func devComposeServiceNames(dir string) map[string]bool {
	file := composeFileIn(dir)
	if file == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return nil
	}
	var doc struct {
		Services map[string]any `yaml:"services"`
	}
	if yaml.Unmarshal(data, &doc) != nil {
		return nil
	}
	out := make(map[string]bool, len(doc.Services))
	for name := range doc.Services {
		out[strings.ToLower(name)] = true
	}
	return out
}

// devComposeBase is the project's name prefix for its network, containers
// and volumes: stable per directory, so a rerun finds its data. Its own
// "-compose" segment keeps a datastore named pg or s3 off the single-app
// --offline containers and volumes (<base>-pg, <base>-s3).
func devComposeBase(dir string) string {
	return strings.TrimSuffix(offlineNames(dir).Postgres, "-pg") + "-compose"
}

// devComposeDataDirs is where each datastore kind keeps its data, for an
// image that declares no VOLUME (datastoreDataDirs).
var devComposeDataDirs = map[string]string{
	"postgres": "/var/lib/postgresql", "postgis": "/var/lib/postgresql",
	"mysql": "/var/lib/mysql", "mariadb": "/var/lib/mysql",
	"redis": "/data", "valkey": "/data",
	"mongodb": "/data/db", "mongo": "/data/db",
}

// devComposeDatastorePorts is the port a datastore kind listens on, published
// on loopback so source services can reach it.
var devComposeDatastorePorts = map[string]int{
	"postgres": 5432, "postgis": 5432, "mysql": 3306, "mariadb": 3306,
	"redis": 6379, "valkey": 6379, "mongodb": 27017, "mongo": 27017,
}

// devComposeSessionKind reports whether the developer session can stand in
// for a datastore of this kind.
func devComposeSessionKind(kind string) bool { return kind == "postgres" || kind == "postgis" }

// devComposeRun is one running project.
type devComposeRun struct {
	flags      devComposeFlags
	docker     doctorDocker
	base       string
	cfg        composeBootConfig
	scan       reposcan.Result
	composeEnv reposcan.ComposeEnv
	plan       composeBootPlan
	// local are the datastores run as containers; session those replaced by
	// the developer session's Postgres.
	local, session []composeBootDatastore
	sources        []reposcan.Workload
	remote         *devLocalRemote
	host           *devComposeHost
	// hostPorts are the loopback ports of every service and local datastore,
	// by lower-cased service name; servePorts the containers' serving ports.
	hostPorts, servePorts map[string]int
	// hostAddrs are the addresses containers reach a loopback port at, by
	// lower-cased name (source services; "" key for the session Postgres).
	hostAddrs map[string]string
	images    map[string]composeBootImage

	mu         sync.Mutex
	outMu      sync.Mutex
	containers map[string]*devComposeContainer
}

// devComposeContainer is a running container service.
type devComposeContainer struct {
	app      composeBootApp
	opts     doctorBootOptions
	stopLogs context.CancelFunc
	logsDone chan struct{}
	reported bool // its exit was printed
}

// cmdDevCompose runs the Compose project in flags.dir until ctx ends.
func cmdDevCompose(ctx context.Context, flags devComposeFlags) error {
	docker, err := newDoctorDocker()
	if err != nil {
		return fmt.Errorf("a Compose project runs with local Docker: %w", err)
	}
	if _, err := docker.run(ctx, "info", "--format", "{{.ServerVersion}}"); err != nil {
		return errors.New("a Compose project runs with local Docker; start Docker and try again")
	}
	// Lock before anything else: a second run must not open a session
	// tunnel or mint bucket credentials only to stop here.
	lock, err := lockDevCompose(flags.dir)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Unlock() }()
	r := &devComposeRun{flags: flags, docker: docker, base: devComposeBase(flags.dir), containers: map[string]*devComposeContainer{},
		hostPorts: map[string]int{}, servePorts: map[string]int{}, hostAddrs: map[string]string{}, images: map[string]composeBootImage{}}
	if r.cfg, r.scan, r.composeEnv, err = loadComposeBoot(ctx, docker, flags.dir); err != nil {
		return err
	}
	r.plan = planComposeBoot(r.cfg, r.scan, nil, nil)
	r.sources = devComposeSources(r.scan, r.plan)
	r.remote = &devLocalRemote{Env: map[string]string{}}
	if !flags.offline && !flags.noRemote {
		r.remote = attachDevLocalRemote(ctx, flags.sourcePath, flags.name, flags.errOut)
	}
	defer r.remote.close()
	r.splitDatastores()
	r.cleanStale(ctx)
	if _, err := docker.run(ctx, "network", "create", "--label", devComposeLabel, r.base); err != nil {
		return fmt.Errorf("create the project network: %w", err)
	}
	defer r.teardown(ctx)
	if err := r.startDatastores(ctx); err != nil {
		return err
	}
	if err := buildComposeBoot(ctx, flags.dir, r.cfg, r.plan); err != nil {
		return fmt.Errorf("build: %w", err)
	}
	if err := r.assignPorts(ctx); err != nil {
		return err
	}
	file, err := (devLocalEnvConfig{path: flags.envPath}).load()
	if err != nil {
		return fmt.Errorf("read the env file: %w", err)
	}
	for _, app := range r.plan.apps {
		if err := r.startContainer(ctx, app, file); err != nil {
			_, _ = fmt.Fprintf(flags.errOut, "! %s did not start: %v\n", app.workload.Name, err)
		}
	}
	srcCtx, stopSources := context.WithCancel(ctx)
	var sources sync.WaitGroup
	defer func() { stopSources(); sources.Wait() }()
	for _, w := range r.sources {
		_, svc, _ := r.cfg.service(w.Name)
		env := r.devComposeEnv(w, svc, devComposeOnHost, nil)
		sources.Add(1)
		go func() { defer sources.Done(); r.runSource(srcCtx, w, env) }()
	}
	r.printBanner(file)
	if flags.beforeServe != nil {
		flags.beforeServe()
	}
	r.loop(ctx)
	_, _ = fmt.Fprintln(flags.out, "\nStopping…")
	return nil
}

// devComposeSources are the selected workloads Gregale builds from source,
// which the boot plan skipped.
func devComposeSources(scan reposcan.Result, plan composeBootPlan) []reposcan.Workload {
	skipped := map[string]bool{}
	for _, c := range plan.skipped {
		skipped[strings.ToLower(c.Service)] = true
	}
	var out []reposcan.Workload
	for _, w := range scan.Workloads {
		if skipped[strings.ToLower(w.Name)] {
			out = append(out, w)
		}
	}
	return out
}

// splitDatastores replaces each Postgres datastore by the session's when the
// session has one; every other datastore runs locally.
func (r *devComposeRun) splitDatastores() {
	for _, d := range r.plan.datastores {
		if r.remote.postgresKey != "" && devComposeSessionKind(d.kind) {
			r.session = append(r.session, d)
			r.remote.note("Datastore %s: the developer session's Postgres (%s) stands in for it", d.service, r.remote.postgresKey)
			continue
		}
		r.local = append(r.local, d)
		where := "a local container, its data kept in volume " + r.base + "-" + api.ServiceDNSName(d.service) + " (--reset wipes it)"
		r.remote.note("Datastore %s: %s", d.service, where)
	}
}

// lockDevCompose holds the project for this run, so a second `dev --local` in
// it does not remove the first one's containers as leftovers.
func lockDevCompose(dir string) (*flock.Flock, error) {
	cache, err := localCacheDir(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cache, 0o700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(cache, "compose.lock"), flock.SetPermissions(0o600))
	locked, err := lock.TryLock()
	if err != nil || !locked {
		_ = lock.Close()
		return nil, errors.New("another gregale dev --local is running this Compose project; stop it first")
	}
	return lock, nil
}

// cleanStale removes what a run that did not stop cleanly left behind.
func (r *devComposeRun) cleanStale(ctx context.Context) {
	// By name: the base is this directory's own, and app containers are
	// started with the boot runner's label (doctorBootRunArgs).
	out, _ := r.docker.run(ctx, "ps", "--all", "--quiet", "--filter", "name=^"+r.base+"-")
	for _, id := range strings.Fields(out) {
		r.docker.remove(ctx, id)
	}
	_, _ = r.docker.run(ctx, "network", "rm", r.base)
}

// teardown stops every container and the network; datastore volumes stay.
func (r *devComposeRun) teardown(ctx context.Context) {
	r.mu.Lock()
	containers := make([]*devComposeContainer, 0, len(r.containers))
	for _, c := range r.containers {
		containers = append(containers, c)
	}
	r.mu.Unlock()
	for _, c := range containers {
		c.stopLogs()
		r.docker.remove(ctx, c.opts.name)
		<-c.logsDone
	}
	for _, d := range r.local {
		r.docker.remove(ctx, r.datastoreName(d))
	}
	rmCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	_, _ = r.docker.run(rmCtx, "network", "rm", r.base)
	if r.host != nil {
		r.host.close()
	}
}

func (r *devComposeRun) datastoreName(d composeBootDatastore) string {
	return r.base + "-" + api.ServiceDNSName(d.service)
}

// startDatastores runs the local datastores with their data volume and a
// loopback port, and waits for each.
func (r *devComposeRun) startDatastores(ctx context.Context) error {
	for _, d := range r.local {
		name := r.datastoreName(d)
		var extra []string
		for i, dir := range r.datastoreDataDirs(ctx, d) {
			volume := name
			if i > 0 {
				// "_" never appears in a service's DNS name, so this is
				// never another datastore's main volume (<base>-<svc>).
				volume += "_" + strconv.Itoa(i+1)
			}
			if r.flags.reset {
				_, _ = r.docker.run(ctx, "volume", "rm", "--force", volume)
			}
			extra = append(extra, "--volume", volume+":"+dir)
		}
		if port := devComposeDatastorePorts[d.kind]; port > 0 {
			extra = append(extra, "--publish", "127.0.0.1::"+strconv.Itoa(port))
		}
		_, _ = fmt.Fprintf(r.flags.errOut, "Starting datastore %s (%s)…\n", d.service, d.image)
		runCtx, cancel := context.WithTimeout(ctx, doctorBootRunTimeout)
		_, err := r.docker.runEnv(runCtx, composeBootEnvPairs(d.env), composeDatastoreRunArgs(r.base, name, devComposeLabel, d, extra)...)
		cancel()
		if err != nil {
			return fmt.Errorf("start datastore %s: %w", d.service, err)
		}
		if c := waitComposeDatastore(ctx, r.docker, name, d); c.Status != "ok" {
			msg := c.Hint
			if c.Fix != "" {
				msg += " " + c.Fix
			}
			if c.Output != "" {
				msg += "\n" + c.Output
			}
			if c.Reason != "" {
				msg = c.Reason
			}
			return fmt.Errorf("datastore %s: %s", d.service, msg)
		}
		if port := devComposeDatastorePorts[d.kind]; port > 0 {
			hp, err := r.publishedPort(ctx, name, port)
			if err != nil {
				return fmt.Errorf("datastore %s: read its local port: %w", d.service, err)
			}
			r.hostPorts[strings.ToLower(d.service)] = hp
		}
	}
	return nil
}

// datastoreDataDirs are where a datastore keeps its data: every VOLUME its
// image declares, in path order so each keeps its named volume across runs,
// else its kind's data directory. A named volume must cover each declared
// path; otherwise Docker mounts an anonymous volume there, which the
// container's removal deletes with the data.
func (r *devComposeRun) datastoreDataDirs(ctx context.Context, d composeBootDatastore) []string {
	inspect := func() (string, error) {
		return r.docker.run(ctx, "image", "inspect", "--format", "{{json .Config.Volumes}}", d.image)
	}
	out, err := inspect()
	if err != nil {
		if _, pullErr := r.docker.run(ctx, "pull", d.image); pullErr == nil {
			out, err = inspect()
		}
	}
	var dirs []string
	if err == nil {
		var volumes map[string]json.RawMessage
		if json.Unmarshal([]byte(strings.TrimSpace(out)), &volumes) == nil {
			for path := range volumes {
				if strings.HasPrefix(path, "/") {
					dirs = append(dirs, path)
				}
			}
		}
	}
	sort.Strings(dirs)
	if len(dirs) == 0 {
		if dir := devComposeDataDirs[d.kind]; dir != "" {
			dirs = []string{dir}
		}
	}
	return dirs
}

// publishedPort is the loopback port Docker published containerPort at.
func (r *devComposeRun) publishedPort(ctx context.Context, name string, containerPort int) (int, error) {
	out, err := r.docker.run(ctx, "port", name, strconv.Itoa(containerPort)+"/tcp")
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if _, port, err := net.SplitHostPort(strings.TrimSpace(line)); err == nil {
			if n, err := strconv.Atoi(port); err == nil {
				return n, nil
			}
		}
	}
	return 0, fmt.Errorf("%s publishes no port for %d", name, containerPort)
}

// hostAccess makes this machine's loopback ports reachable from the
// containers, set up on first use: only source services and the session
// Postgres need it.
func (r *devComposeRun) hostAccess(ctx context.Context) (*devComposeHost, error) {
	if r.host != nil {
		return r.host, nil
	}
	h, err := newDevComposeHost(ctx, r.docker, r.base, r.flags.errOut)
	if err != nil {
		return nil, err
	}
	r.host = h
	return h, nil
}

// assignPorts reads each container's serving port and gives every service
// with a listener a loopback port: --port, then the following ports, in
// start order then source services, skipping busy ones.
func (r *devComposeRun) assignPorts(ctx context.Context) error {
	next := r.flags.port
	if next <= 0 {
		next = devLocalDefaultPort
	}
	taken := map[int]bool{}
	for _, p := range r.hostPorts {
		taken[p] = true
	}
	take := func() int {
		for p := next; p < next+200 && p <= 65535; p++ {
			if !taken[p] && loopbackPortFree(strconv.Itoa(p)) {
				taken[p], next = true, p+1
				return p
			}
		}
		return 0
	}
	for _, app := range r.plan.apps {
		img, ok := readLocalDockerImage(ctx, app.image)
		if !ok && !app.build {
			if _, err := r.docker.run(ctx, "pull", "--platform", "linux/amd64", app.image); err != nil {
				return fmt.Errorf("pull %s for %s: %w", app.image, app.workload.Name, err)
			}
			img, ok = readLocalDockerImage(ctx, app.image)
		}
		facts := composeBootImageFacts(img, ok)
		r.images[app.workload.Name] = facts
		if projectBootMode(app.workload) != "" {
			continue
		}
		key := strings.ToLower(app.workload.Name)
		r.servePorts[key] = composeBootPort(app, facts)
		p := take()
		if p == 0 {
			return fmt.Errorf("no free local port for %s; pass --port", app.workload.Name)
		}
		r.hostPorts[key] = p
	}
	for _, w := range r.sources {
		p := take()
		if p == 0 {
			return fmt.Errorf("no free local port for %s; pass --port", w.Name)
		}
		key := strings.ToLower(w.Name)
		r.hostPorts[key] = p
		host, err := r.hostAccess(ctx)
		if err != nil {
			return fmt.Errorf("make %s reachable from the containers: %w", w.Name, err)
		}
		addr, err := host.expose(ctx, p)
		if err != nil {
			return fmt.Errorf("make %s reachable from the containers: %w", w.Name, err)
		}
		r.hostAddrs[key] = addr
	}
	if r.remote.postgresKey != "" {
		if u, err := url.Parse(r.remote.Env[r.remote.postgresKey]); err == nil {
			if port, err := strconv.Atoi(u.Port()); err == nil {
				host, err := r.hostAccess(ctx)
				if err != nil {
					return fmt.Errorf("make the session Postgres reachable from the containers: %w", err)
				}
				addr, err := host.expose(ctx, port)
				if err != nil {
					return fmt.Errorf("make the session Postgres reachable from the containers: %w", err)
				}
				r.hostAddrs[""] = addr
			}
		}
	}
	return nil
}

// devComposeSide is how one service reaches the others: from a container
// on the project network, or from a process on this machine.
type devComposeSide int

const (
	devComposeInContainer devComposeSide = iota
	devComposeOnHost
)

// devComposeEnv assembles a service's env, lowest precedence first: its
// Compose environment less the keys Gregale provides; the URL of each
// datastore it uses under its conventional key; GREGALE_SERVICE_<NAME>_URL
// and _HOST for each sibling it depends on; the session's values; the env
// file (PORT excepted). A container keeps a Compose datastore value it sets
// itself, which names the datastore's alias on the network; a session
// datastore and a source service always get a URL they can reach.
func (r *devComposeRun) devComposeEnv(w reposcan.Workload, svc composeBootService, side devComposeSide, file []string) map[string]string {
	env := map[string]string{}
	for key, value := range composeBootEnvValues(svc.Environment) {
		if !projectsetup.PlatformProvidedEnvKey(key) {
			env[key] = value
		}
	}
	type store struct {
		d       composeBootDatastore
		session bool
	}
	var stores []store
	for _, d := range r.local {
		stores = append(stores, store{d: d})
	}
	for _, d := range r.session {
		stores = append(stores, store{d: d, session: true})
	}
	for _, s := range stores {
		for _, c := range projectsetup.ManagedConsumers(r.composeEnv, r.scan.Workloads, s.d.service, s.d.hint) {
			if !strings.EqualFold(c.Workload, w.Name) {
				continue
			}
			if _, set := env[c.EnvKey]; set && !s.session && side == devComposeInContainer {
				continue
			}
			if u := r.datastoreURL(s.d, s.session, side); u != "" {
				env[c.EnvKey] = u
			}
		}
	}
	for _, dep := range w.DependsOn {
		if host, port, ok := r.serviceAddr(dep, side); ok {
			env[api.ServiceBindingEnvKey(dep)] = "http://" + net.JoinHostPort(host, strconv.Itoa(port))
			env[api.ServiceBindingHostEnvKey(dep)] = host
		}
	}
	for key, value := range r.remote.Env {
		// The session Postgres reaches only the consumers of the Compose
		// Postgres it stands in for (above); under its key a consumer of a
		// local MySQL or Mongo keeps that datastore's URL.
		if key == r.remote.postgresKey {
			continue
		}
		env[key] = value
	}
	for _, kv := range file {
		key, value, _ := strings.Cut(kv, "=")
		if key != "PORT" {
			env[key] = value
		}
	}
	return env
}

// datastoreURL is the URL a service on side reaches datastore d at.
func (r *devComposeRun) datastoreURL(d composeBootDatastore, session bool, side devComposeSide) string {
	if session {
		u := r.remote.Env[r.remote.postgresKey]
		if side == devComposeInContainer {
			u = devComposeRehost(u, r.hostAddrs[""])
		}
		return u
	}
	u := composeBootDatastoreURL(d)
	if side == devComposeOnHost && u != "" {
		port, ok := r.hostPorts[strings.ToLower(d.service)]
		if !ok {
			return ""
		}
		u = devComposeRehost(u, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	}
	return u
}

// serviceAddr is the host and port a service on side reaches sibling dep at.
func (r *devComposeRun) serviceAddr(dep string, side devComposeSide) (string, int, bool) {
	key := strings.ToLower(strings.TrimSpace(dep))
	if addr, ok := r.hostAddrs[key]; ok && key != "" {
		// A source service: a loopback port, reached from a container
		// through the host address.
		if side == devComposeOnHost {
			return "127.0.0.1", r.hostPorts[key], true
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return "", 0, false
		}
		n, _ := strconv.Atoi(port)
		return host, n, true
	}
	port, ok := r.servePorts[key]
	if !ok {
		return "", 0, false
	}
	if side == devComposeOnHost {
		hp, ok := r.hostPorts[key]
		return "127.0.0.1", hp, ok
	}
	return api.ServiceDNSName(dep) + ".svc.gregale", port, true
}

// devComposeRehost replaces the host and port of a URL; "" keeps it.
func devComposeRehost(raw, hostPort string) string {
	if hostPort == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	u.Host = hostPort
	return u.String()
}

// startContainer starts (or restarts) a container service and follows its
// logs.
func (r *devComposeRun) startContainer(ctx context.Context, app composeBootApp, file []string) error {
	key := strings.ToLower(app.workload.Name)
	env := r.devComposeEnv(app.workload, app.service, devComposeInContainer, file)
	opts := composeBootOptions(app, r.images[app.workload.Name], r.base, composeBootEnvPairs(env), 0, "", false)
	opts.hostPort = r.hostPorts[key]
	r.mu.Lock()
	old := r.containers[key]
	r.mu.Unlock()
	if old != nil {
		old.stopLogs()
		r.docker.remove(ctx, old.opts.name)
		<-old.logsDone
	} else {
		r.docker.remove(ctx, opts.name)
	}
	if _, problem := startDoctorBoot(ctx, r.docker, opts); problem != nil {
		// A failed run can leave a created container attached to the
		// network, which would keep the network from being removed.
		r.docker.remove(ctx, opts.name)
		r.mu.Lock()
		delete(r.containers, key)
		r.mu.Unlock()
		return errors.New(problem.Hint)
	}
	logCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	c := &devComposeContainer{app: app, opts: opts, stopLogs: stop, logsDone: make(chan struct{})}
	r.mu.Lock()
	r.containers[key] = c
	r.mu.Unlock()
	go func() {
		defer close(c.logsDone)
		r.followLogs(logCtx, app.workload.Name, opts.name)
	}()
	return nil
}

// followLogs streams a container's output with the service name in front.
func (r *devComposeRun) followLogs(ctx context.Context, service, name string) {
	out := r.prefixed(service, r.flags.out)
	defer out.flush()
	cmd := exec.CommandContext(ctx, r.docker.bin, "logs", "--follow", name) //nolint:gosec // argv only; the binary is the customer's Docker client.
	cmd.Stdout, cmd.Stderr = out, out
	_ = cmd.Run()
}

// runSource runs a source service with the dev --local app loop until ctx
// ends. A failure is printed; the other services keep running.
func (r *devComposeRun) runSource(ctx context.Context, w reposcan.Workload, env map[string]string) {
	root := filepath.Join(r.flags.dir, filepath.FromSlash(w.RootDir))
	out, errOut := r.prefixed(w.Name, r.flags.out), r.prefixed(w.Name, r.flags.errOut)
	defer out.flush()
	defer errOut.flush()
	base := append(os.Environ(), composeBootEnvPairs(env)...)
	plan, err := planDevLocalApp(root, "")
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "! not started: %v\n", err)
		return
	}
	envConfig := devLocalEnvConfig{path: r.flags.envPath, base: base}
	start, err := envConfig.load()
	if err != nil {
		_, _ = fmt.Fprintf(errOut, "! not started: read the env file: %v\n", err)
		return
	}
	err = serveDevLocalApp(ctx, devLocalAppOptions{
		root: root, plan: plan, env: start, envConfig: envConfig,
		port: r.hostPorts[strings.ToLower(w.Name)], noReload: r.flags.noReload, out: out, errOut: errOut,
	})
	if err != nil && ctx.Err() == nil {
		_, _ = fmt.Fprintf(errOut, "! stopped: %v\n", err)
	}
}

// printBanner lists where each service runs.
func (r *devComposeRun) printBanner(file []string) {
	w := r.flags.out
	r.outMu.Lock()
	defer r.outMu.Unlock()
	for _, n := range r.remote.notes {
		_, _ = fmt.Fprintln(w, n)
	}
	_, _ = fmt.Fprintf(w, "\nRunning Compose project %s on this machine (ctrl-c to stop):\n", r.cfg.Name)
	type row struct{ name, where, what string }
	var rows []row
	for _, app := range r.plan.apps {
		key := strings.ToLower(app.workload.Name)
		what := "container " + app.image
		if app.build {
			what = "container (built)"
		}
		where := "no listener (" + projectBootMode(app.workload) + ")"
		if p, ok := r.hostPorts[key]; ok {
			where = "http://localhost:" + strconv.Itoa(p)
		}
		r.mu.Lock()
		_, running := r.containers[key]
		r.mu.Unlock()
		if !running {
			where = "not started (see above)"
		}
		rows = append(rows, row{app.workload.Name, where, what})
	}
	for _, s := range r.sources {
		rows = append(rows, row{s.Name, "http://localhost:" + strconv.Itoa(r.hostPorts[strings.ToLower(s.Name)]), "source, on this machine"})
	}
	for _, d := range r.local {
		where := ""
		if p, ok := r.hostPorts[strings.ToLower(d.service)]; ok {
			where = "localhost:" + strconv.Itoa(p)
		}
		rows = append(rows, row{d.service, where, "datastore " + d.image})
	}
	for _, row := range rows {
		_, _ = fmt.Fprintf(w, "  %-16s %-26s %s\n", row.name, row.where, row.what)
	}
	have := map[string]bool{}
	for _, kv := range file {
		key, _, _ := strings.Cut(kv, "=")
		have[key] = true
	}
	for _, svc := range r.cfg.Services {
		for key := range svc.Environment {
			have[key] = true
		}
	}
	if missing := r.remote.missingSecrets(func(k string) bool { return have[k] }); len(missing) > 0 && r.remote.App != "" {
		_, _ = fmt.Fprintf(w, "Secrets stay on Gregale. %s has these keys: %s. Add the ones the services need to an --env-file.\n", r.remote.App, strings.Join(missing, ", "))
	}
	reload := "Saving a build service's source rebuilds and restarts it."
	if r.flags.noReload {
		reload = "Reload is off (--no-reload)."
	}
	_, _ = fmt.Fprintf(w, "\nService URLs use each service's own port, not Gregale's service proxy. %s Check memory limits and snapshots with gregale dev.\n\n", reload)
}

// loop watches containers for exits and, unless --no-reload, build contexts
// and the env file for changes, until ctx ends.
func (r *devComposeRun) loop(ctx context.Context) {
	envConfig := devLocalEnvConfig{path: r.flags.envPath}
	envPrint := envConfig.fingerprint()
	// attempted is the source each build service was last built from, built
	// or not, so a failed build or start waits for the next edit instead of
	// retrying.
	attempted := map[string][sha256.Size]byte{}
	for _, app := range r.plan.apps {
		if app.build {
			if sum, err := devComposeBuildFingerprint(app); err == nil {
				attempted[strings.ToLower(app.workload.Name)] = sum
			}
		}
	}
	type pending struct {
		sum   [sha256.Size]byte
		since time.Time
	}
	changed := map[string]pending{}
	watch := time.NewTicker(devLocalPollInterval)
	defer watch.Stop()
	states := time.NewTicker(devComposeStatePoll)
	defer states.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-states.C:
			r.reportExits(ctx)
		case <-watch.C:
			if r.flags.noReload {
				continue
			}
			if now := envConfig.fingerprint(); now != envPrint {
				envPrint = now
				r.restartAll(ctx, "The env file changed")
				continue
			}
			for _, app := range r.plan.apps {
				if !app.build {
					continue
				}
				sum, err := devComposeBuildFingerprint(app)
				if err != nil {
					continue // editors rename and remove files while we scan
				}
				key := strings.ToLower(app.workload.Name)
				if sum == attempted[key] {
					delete(changed, key)
					continue
				}
				if p, ok := changed[key]; !ok || p.sum != sum {
					changed[key] = pending{sum: sum, since: time.Now()}
					continue
				}
				if time.Since(changed[key].since) < devWatchSettleInterval {
					continue
				}
				delete(changed, key)
				attempted[key] = sum
				r.rebuild(ctx, app)
			}
		}
	}
}

// devComposeBuildFingerprint covers a build service's context, selected as
// the developer upload selects it (.dockerignore honoured), and its
// Dockerfile.
func devComposeBuildFingerprint(app composeBootApp) ([sha256.Size]byte, error) {
	b := app.service.Build
	if b == nil {
		return [sha256.Size]byte{}, errors.New("not a build service")
	}
	var extra []string
	if b.DockerfileInline == "" {
		file := b.Dockerfile
		if file == "" {
			file = "Dockerfile"
		}
		if !filepath.IsAbs(file) {
			file = filepath.Join(b.Context, file)
		}
		extra = append(extra, file)
	}
	return devSourceFingerprint(b.Context, extra...)
}

// rebuild builds one service and restarts its container; a failed build
// keeps the running container. The new image's serving port and HEALTHCHECK
// apply; a changed port restarts every container, so its siblings get the
// new service URL.
func (r *devComposeRun) rebuild(ctx context.Context, app composeBootApp) {
	name, _, _ := r.cfg.service(app.workload.Name)
	r.say(r.flags.errOut, "Rebuilding %s…\n", app.workload.Name)
	if _, err := runDockerEnv(ctx, r.flags.dir, composeBuildEnv(), "compose", "-f", composeFileIn(r.flags.dir), "build", name); err != nil {
		if ctx.Err() == nil {
			r.say(r.flags.errOut, "! %s did not build; the previous version keeps running. %v\n", app.workload.Name, err)
		}
		return
	}
	img, ok := readLocalDockerImage(ctx, app.image)
	facts := composeBootImageFacts(img, ok)
	r.images[app.workload.Name] = facts
	key := strings.ToLower(app.workload.Name)
	if old, listens := r.servePorts[key]; listens {
		if port := composeBootPort(app, facts); port != old {
			r.servePorts[key] = port
			r.restartAll(ctx, fmt.Sprintf("%s now serves on port %d, so the others reach it there", app.workload.Name, port))
			return
		}
	}
	file, err := (devLocalEnvConfig{path: r.flags.envPath}).load()
	if err != nil {
		r.say(r.flags.errOut, "! could not read the env file: %v\n", err)
		return
	}
	if err := r.startContainer(ctx, app, file); err != nil {
		r.say(r.flags.errOut, "! %s did not restart: %v\n", app.workload.Name, err)
		return
	}
	r.say(r.flags.out, "Restarted %s.\n", app.workload.Name)
}

// restartAll restarts every container with the env file's new values.
func (r *devComposeRun) restartAll(ctx context.Context, reason string) {
	file, err := (devLocalEnvConfig{path: r.flags.envPath}).load()
	if err != nil {
		r.say(r.flags.errOut, "! could not read the env file: %v; fix it and save again\n", err)
		return
	}
	r.say(r.flags.out, "%s; restarting the containers.\n", reason)
	for _, app := range r.plan.apps {
		if err := r.startContainer(ctx, app, file); err != nil {
			r.say(r.flags.errOut, "! %s did not restart: %v\n", app.workload.Name, err)
		}
	}
}

// reportExits prints, once, each container that stopped.
func (r *devComposeRun) reportExits(ctx context.Context) {
	r.mu.Lock()
	var check []*devComposeContainer
	for _, c := range r.containers {
		if !c.reported {
			check = append(check, c)
		}
	}
	r.mu.Unlock()
	sort.Slice(check, func(i, j int) bool { return check[i].app.workload.Name < check[j].app.workload.Name })
	for _, c := range check {
		st, err := r.docker.state(ctx, c.opts.name)
		if err != nil || st.running {
			continue
		}
		r.mu.Lock()
		c.reported = true
		r.mu.Unlock()
		var how string
		switch {
		case st.oomKilled:
			how = "was killed for using more than its Compose memory limit"
		case st.exitCode == 0 && projectBootMode(c.app.workload) == api.ExecutionModeJob:
			how = "finished"
		default:
			how = fmt.Sprintf("exited with code %d", st.exitCode)
		}
		next := " Fix it and save to rebuild it."
		if !c.app.build {
			next = " It restarts when the env file changes or with a new run."
		}
		if r.flags.noReload {
			next = ""
		}
		r.say(r.flags.errOut, "! %s %s.%s\n", c.app.workload.Name, how, next)
	}
}

// say writes a line between service output lines.
func (r *devComposeRun) say(w io.Writer, format string, args ...any) {
	r.outMu.Lock()
	defer r.outMu.Unlock()
	_, _ = fmt.Fprintf(w, format, args...)
}

// prefixed writes whole lines to w with the service name in front.
func (r *devComposeRun) prefixed(service string, w io.Writer) *devComposePrefixWriter {
	return &devComposePrefixWriter{mu: &r.outMu, w: w, prefix: fmt.Sprintf("%-12s| ", service)}
}

type devComposePrefixWriter struct {
	mu     *sync.Mutex
	w      io.Writer
	prefix string
	buf    []byte
	bufMu  sync.Mutex
}

func (p *devComposePrefixWriter) Write(b []byte) (int, error) {
	p.bufMu.Lock()
	defer p.bufMu.Unlock()
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			break
		}
		p.writeLine(p.buf[:i+1])
		p.buf = p.buf[i+1:]
	}
	return len(b), nil
}

func (p *devComposePrefixWriter) flush() {
	p.bufMu.Lock()
	defer p.bufMu.Unlock()
	if len(p.buf) > 0 {
		p.writeLine(append(p.buf, '\n'))
		p.buf = nil
	}
}

func (p *devComposePrefixWriter) writeLine(line []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _ = io.WriteString(p.w, p.prefix)
	_, _ = p.w.Write(line)
}

// devComposeHost makes loopback ports on this machine reachable from the
// project's containers: Docker Desktop forwards host.docker.internal to the
// host's loopback; a Linux engine reaches the host at the network gateway,
// where a relay forwards to loopback.
type devComposeHost struct {
	desktop bool
	gateway string
	mu      sync.Mutex
	relays  []net.Listener
}

func newDevComposeHost(ctx context.Context, docker doctorDocker, network string, warn io.Writer) (*devComposeHost, error) {
	osName, _ := docker.run(ctx, "info", "--format", "{{.OperatingSystem}}")
	if strings.Contains(osName, "Docker Desktop") || strings.Contains(osName, "OrbStack") {
		return &devComposeHost{desktop: true}, nil
	}
	if runtime.GOOS != "linux" {
		// Colima, Podman machine, Lima and the like run the engine in a VM
		// whose gateway is not this machine; a relay there is unreachable.
		_, _ = fmt.Fprintf(warn, "! Containers reach this machine at host.docker.internal, which %s may not route to this machine's loopback. If a container cannot reach a source service or the session database, use Docker Desktop or OrbStack, or give that service a Dockerfile.\n", strings.TrimSpace(osName))
		return &devComposeHost{desktop: true}, nil
	}
	out, err := docker.run(ctx, "network", "inspect", "--format", "{{range .IPAM.Config}}{{.Gateway}} {{end}}", network)
	if err != nil {
		return nil, fmt.Errorf("read the project network's gateway: %w", err)
	}
	for _, gw := range strings.Fields(out) {
		if ip := net.ParseIP(gw); ip != nil && ip.To4() != nil {
			return &devComposeHost{gateway: gw}, nil
		}
	}
	return nil, fmt.Errorf("the project network %s has no IPv4 gateway", network)
}

// expose returns the host:port containers reach loopback port at.
func (h *devComposeHost) expose(ctx context.Context, port int) (string, error) {
	if h.desktop {
		return net.JoinHostPort("host.docker.internal", strconv.Itoa(port)), nil
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(h.gateway, "0"))
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	h.relays = append(h.relays, ln)
	h.mu.Unlock()
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go devComposeRelay(ctx, conn, target)
		}
	}()
	return ln.Addr().String(), nil
}

func devComposeRelay(ctx context.Context, conn net.Conn, target string) {
	defer func() { _ = conn.Close() }()
	up, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", target)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	// Each direction ends with a half-close, so a client that shuts down its
	// write side after the request still gets the whole response.
	pipe := func(dst, src net.Conn, done chan<- struct{}) {
		_, _ = io.Copy(dst, src)
		if tcp, ok := dst.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
		done <- struct{}{}
	}
	done := make(chan struct{}, 2)
	go pipe(up, conn, done)
	go pipe(conn, up, done)
	for range 2 {
		select {
		case <-done:
		case <-ctx.Done():
			return
		}
	}
}

func (h *devComposeHost) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, ln := range h.relays {
		_ = ln.Close()
	}
	h.relays = nil
}
