package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectsetup"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/reposcan"
)

func cmdDeployCheck(args []string) int {
	if slices.ContainsFunc(args, func(arg string) bool {
		return arg == "--supabase" || arg == "--supabase=true"
	}) {
		return cmdDeployCheckSupabase(args)
	}

	// ADR-20261026145832: deploy check is the one pre-deploy check. Without
	// --project it checks local source or an image, as `gregale doctor` does.
	if !slices.ContainsFunc(args, func(arg string) bool { return arg == "--project" || arg == "--project=true" }) {
		if name := deployCheckProjectOnlyFlag(args); name != "" {
			PrintUsage(osStderr, fmt.Sprintf("--%s needs --project: it checks project release prerequisites\nusage: gregale deploy check --project --%s ...", name, name), "deploy")
			return 1
		}
		return cmdDoctor(args)
	}
	fs := newFlagSet("deploy check", flag.ContinueOnError)
	project := fs.Bool("project", false, "check the complete project without submitting a deployment")
	slug := fs.String("project-slug", "", "project slug (defaults to linked context or selected directory)")
	path := fs.String("path", "", "selected local source directory")
	source := fs.String("source", "auto", "local source policy: auto, head or worktree")
	worktree := fs.Bool("worktree", false, "check local working tree changes")
	request := api.ProjectDeploymentCheckRequest{}
	fs.StringVar(&request.Environment, "environment", "production", "destination environment")
	fs.StringVar(&request.FromEnvironment, "from", "", "check an environment promotion instead of local source")
	fs.StringVar(&request.ExpectedStateHash, "expected-state", "", "compare the state hash from a previous check")
	fs.BoolVar(&request.Atomic, "atomic", false, "check atomic source release prerequisites")
	fs.BoolVar(&request.AddServices, "add-services", false, "check HTTP service addition prerequisites")
	fs.BoolVar(&request.Verify, "verify", false, "check critical health verification prerequisites")
	fs.BoolVar(&request.Workers, "workers", false, "check push worker release prerequisites")
	fs.BoolVar(&request.WorkerHealth, "worker-health", false, "require worker delivery health during deployment")
	fs.BoolVar(&request.Migrate, "migrate", false, "check a declared backward-compatible migration")
	fs.BoolVar(&request.Progressive, "progressive", false, "check progressive rollout prerequisites")
	fs.BoolVar(&request.Stabilize, "stabilize", false, "check post-success monitoring prerequisites")
	fs.BoolVar(&request.SyncConfig, "sync-config", false, "check synchronized environment promotion configuration")
	configFile := fs.String("config-file", "", "proposed paired non-secret release configuration")
	secretsFile := fs.String("secrets-file", "", "proposed secret file; only key names leave this machine")
	dockerConfig := fs.String("docker-config", "", "with --atomic, read Compose image tags with this Docker config (default ~/.docker)")
	localImages := fs.Bool("local-images", false, "with --atomic, check the services `deploy --local-images` would upload from local Docker")
	if fs.Parse(args) != nil || fs.NArg() != 0 || !*project {
		PrintUsage(osStderr, "usage: gregale deploy check --project [--project-slug SLUG] [--path DIR] [--atomic [--verify] [--local-images] [--docker-config DIR]] [--from ENV --env ENV --sync-config] [--json]", "deploy")
		return 1
	}
	if request.FromEnvironment != "" && (*path != "" || *configFile != "" || *secretsFile != "" || *source != "auto" || *worktree) {
		return printErr("Invalid readiness input", errors.New("environment promotion checks cannot include local source or files"))
	}
	root, err := os.Getwd()
	if err != nil {
		return printErr("Cannot select source", err)
	}
	if *path != "" {
		root, err = filepath.Abs(*path)
		if err != nil {
			return printErr("Cannot select source", err)
		}
	}
	if *slug == "" {
		linked, _, linkErr := targetProjectContext(root)
		if linkErr == nil {
			*slug = linked.Project
		} else if !errors.Is(linkErr, errProjectContextNotFound) {
			return printErr("Invalid linked project", linkErr)
		} else {
			*slug = sanitizeProjectSlug(filepath.Base(root))
		}
	}
	if !api.ValidProjectSlug(*slug) || !api.ValidProjectEnvironmentSlug(request.Environment) {
		return printErr("Invalid readiness target", errors.New("select a valid project slug and destination environment"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *configFile != "" {
		request.ReleaseConfig, err = readProjectReleaseConfig(*configFile)
		if err != nil {
			return printErr("Invalid release configuration", err)
		}
	}
	if request.FromEnvironment == "" {
		mode, modeErr := resolveDeploySourceMode(*source, flagSetWasSet(fs)["source"], *worktree, false, false)
		if modeErr != nil {
			return printErr("Invalid source selection", modeErr)
		}
		selected, cleanup, sourceErr := deploymentCheckSource(root, *path, mode, request.Atomic)
		if sourceErr != nil {
			return printErr("Cannot inspect selected source", sourceErr)
		}
		defer cleanup()
		if err = deploymentCheckWorkloads(selected, *secretsFile, func() api.Limits { return deployCheckLimits(client) }, &request); err != nil {
			return printErr("Cannot inspect project", err)
		}
		if *localImages && !request.Atomic {
			return printErr("Invalid flags", errors.New("--local-images applies to an --atomic check"))
		}
		if request.Atomic {
			// Pin image tags and name the local uploads as the release
			// would, so the check judges the images the release deploys.
			local := map[string]bool{}
			if *localImages {
				images, imagesErr := previewComposeLocalImages(context.Background(), selected, nil, nil)
				if imagesErr != nil {
					return printErr("Could not read local images", imagesErr)
				}
				for _, image := range images {
					request.LocalImages = append(request.LocalImages, image.service)
					local[strings.ToLower(image.service)] = true
				}
			}
			resolver := oci.NewRegistryClient(oci.WithHTTPClient(oci.NewEgressHTTPClient()))
			if request.ImagePins, err = resolveAtomicImagePins(context.Background(), selected, local, resolver, dockerConfigImageCredentials(*dockerConfig)); err != nil {
				return printErr("Could not pin image tags", err)
			}
		}
	}
	result, err := client.CheckProjectDeployment(context.Background(), *slug, request)
	if err != nil {
		result = api.ProjectDeploymentReadiness{SchemaVersion: 1, ProjectSlug: *slug, Environment: request.Environment, FromEnvironment: request.FromEnvironment, Status: "unknown", CheckedAt: time.Now().UTC(), Checks: []api.ProjectDeploymentCheck{{Code: "readiness_unavailable", Status: "unknown", Message: "The server could not return a valid readiness report.", Remedy: "Check authentication and read access, retry unavailable reads, and use a server that supports deployment readiness."}}}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		renderDeploymentCheck(result)
	}
	return deploymentCheckExitCode(result)
}

func deploymentCheckSource(root, sourcePath string, mode deploySourceMode, atomic bool) (string, func(), error) {
	checkWorktree := func() (string, func(), error) {
		if !atomic {
			return root, func() {}, nil
		}
		return atomicDeploymentCheckSource(root, "")
	}
	if mode == deploySourceWorktree {
		return checkWorktree()
	}
	var provenance zeroConfigProvenance
	var ok bool
	var err error
	if mode == deploySourceHEAD {
		provenance, err = resolveExplicitHeadProvenance(root)
		ok = err == nil
	} else {
		provenance, ok, err = resolveZeroConfigProvenance(root)
	}
	if !ok {
		if mode == deploySourceAuto && (errors.Is(err, ErrNotInGitRepo) || errors.Is(err, ErrNoGitRemote)) {
			return checkWorktree()
		}
		return "", nil, err
	}
	archive, selected, cleanup, err := materializeCommittedGitSource(provenance, root, "", sourcePath, "")
	if err != nil || !atomic {
		return selected, cleanup, err
	}
	defer cleanup()
	return atomicDeploymentCheckSource(selected, archive)
}

// Readiness inspects a local copy of the same archive that deploy would send.
// This honors ignore rules and regularizes in-tree links just as deploy does.
func atomicDeploymentCheckSource(root, gitArchive string) (string, func(), error) {
	const capMB = int(deployArchiveMaxCompressedBytes >> 20)
	var packed string
	var err error
	if gitArchive != "" {
		packed, _, _, err = packGitArchive(gitArchive, capMB, modeWarn, nil, dockerfileSource(root))
	} else {
		excludes, _ := excludeDeployCredentials(root, dockerfileSource(root))
		overrides, findings, scanErr := scanAndRedactEnvFiles(root, modeWarn)
		_, scanErr = withoutExcludedFindings(root, excludes, findings, scanErr)
		if scanErr != nil {
			return "", nil, scanErr
		}
		packed, _, _, err = autoPackSource(root, root, false, capMB, overrides, excludes...)
	}
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = os.Remove(packed) }()
	_, source, cleanup, err := materializeDeployArchive(packed)
	return source, cleanup, err
}

// deployCheckLimits are the account plan's limits, which bound the Compose
// values an env import writes. An unreadable account checks with Free's.
func deployCheckLimits(client *Client) api.Limits {
	if acct, err := client.Whoami(context.Background()); err == nil {
		if limits, ok := api.LimitsFor(api.Plan(acct.Plan)); ok {
			return limits
		}
	}
	limits, _ := api.LimitsFor(api.PlanFree)
	return limits
}

// limits is read only when the Compose file opts in to the env import.
func deploymentCheckWorkloads(root, secretsFile string, limits func() api.Limits, request *api.ProjectDeploymentCheckRequest) error {
	fsys := os.DirFS(root)
	scan, err := reposcan.Scan(fsys)
	if err != nil {
		return err
	}
	if len(scan.Workloads) == 0 {
		return errors.New("no deployable project workloads were detected")
	}
	// The deploy writes opted-in plain Compose values
	// (x-gregale-env-import), so their keys are provided, as in the
	// project plan; only key names leave this machine. An unreadable
	// environment imports nothing, as on the server.
	composeEnv, envErr := reposcan.ReadComposeEnv(fsys)
	if envErr != nil {
		composeEnv = reposcan.ComposeEnv{}
	}
	composeEnv = composeEnv.WithMeshServices(scan.Workloads)
	var importLimits api.Limits
	if composeEnv.ImportsAny() {
		importLimits = limits()
	}
	callable := make([]string, 0, len(scan.Workloads))
	for _, workload := range scan.Workloads {
		callable = append(callable, workload.Name)
	}
	var provided []string
	if secretsFile != "" {
		pairs, err := readSecretsFile(secretsFile)
		if err != nil {
			return err
		}
		for _, pair := range pairs {
			provided = append(provided, pair.Key)
		}
	}
	for _, workload := range scan.Workloads {
		keys := slices.Clone(provided)
		imported := projectsetup.PlanEnvImport(composeEnv, workload.Name, callable, importLimits, true).Values
		for _, key := range slices.Sorted(maps.Keys(imported)) {
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
		}
		item := reposcan.DeploymentCheckWorkload(workload)
		item.ProvidedKeys = keys
		if request.Atomic && workload.Image != "" {
			present, err := gregalemanifest.HasSourceManifest(fsys, workload.RootDir)
			if err != nil {
				return errors.New("the workload source could not be checked for a Gregale manifest")
			}
			item.SourceManifestPresent = &present
			request.Workloads = append(request.Workloads, item)
			continue
		}
		manifest, present, err := gregalemanifest.Load(filepath.Join(root, filepath.FromSlash(workload.RootDir)))
		if err != nil {
			return errors.New("a workload manifest could not be parsed")
		}
		if present && manifest != nil {
			if err := manifest.Validate(); err != nil {
				return errors.New("a workload manifest is invalid")
			}
			if len(scan.Workloads) == 1 && manifest.Release != nil && manifest.Release.Command != "" {
				item.ReleaseCommand = []string{manifest.Release.Command}
				item.ReleaseCommandShell = true
			}
		}
		request.Workloads = append(request.Workloads, item)
	}
	for _, managed := range scan.Managed {
		request.Managed = append(request.Managed, managed.Name)
	}
	return nil
}

func deploymentCheckExitCode(report api.ProjectDeploymentReadiness) int {
	switch api.DeploymentReadinessStatus(report.Checks) {
	case "ready":
		return 0
	case "blocked":
		return 1
	default:
		return 2
	}
}
func renderDeploymentCheck(report api.ProjectDeploymentReadiness) {
	_, _ = fmt.Fprintf(osStdout, "Deployment readiness %s (%s): %s\n", report.ProjectSlug, report.Environment, strings.ToUpper(report.Status))
	for _, check := range report.Checks {
		label := check.Code
		if check.Workload != "" {
			label = check.Workload + "/" + label
		}
		_, _ = fmt.Fprintf(osStdout, "  %s [%s]: %s", strings.ToUpper(check.Status), label, check.Message)
		if check.Observed != nil && check.Limit != nil {
			_, _ = fmt.Fprintf(osStdout, " (required %d; limit %d)", *check.Observed, *check.Limit)
		}
		_, _ = fmt.Fprintln(osStdout)
		if check.Status != "passed" && check.Remedy != "" {
			_, _ = fmt.Fprintf(osStdout, "    Fix: %s\n", check.Remedy)
		}
	}
	_, _ = fmt.Fprintln(osStdout, "Checks cover declared inputs and current control-plane state; deployment still validates source and runtime health.")
}

// deployCheckProjectOnly names the flags only `deploy check --project`
// defines. Without --project, deploy check is doctor, which answered
// "unknown flag" for them (CLI audit 2026-10-31).
var deployCheckProjectOnly = map[string]bool{
	"project-slug": true, "source": true, "worktree": true, "environment": true, "env": true,
	"from": true, "expected-state": true, "atomic": true, "add-services": true, "verify": true,
	"workers": true, "worker-health": true, "migrate": true, "progressive": true, "stabilize": true,
	"sync-config": true, "config-file": true, "secrets-file": true,
}

// deployCheckProjectOnlyFlag returns the first project-only flag in args,
// or "" when there is none. Arguments after "--" are positional.
func deployCheckProjectOnlyFlag(args []string) string {
	for _, arg := range args {
		if arg == "--" {
			return ""
		}
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name := strings.TrimLeft(arg, "-")
		if i := strings.IndexByte(name, '='); i >= 0 {
			name = name[:i]
		}
		if deployCheckProjectOnly[name] {
			return name
		}
	}
	return ""
}

func deploymentCheckCommand() cliSub {
	return cliSub{Name: "check", Short: "Check local source, an image or project prerequisites before deploying", Notes: []string{"Without --project, checks local source or an image, as `gregale doctor` does; with --project, checks the project's release prerequisites against current state.", "Flags marked \"with --project\" are refused without --project.", "Without --project, a variable the source reads but .env, .gregale/env.json and the app's env and secrets do not declare is an error; when the app's env cannot be read (no linked app or --app, or logged out), it is a warning."}, Examples: []string{"gregale deploy check", "gregale deploy check --image ghcr.io/acme/api:1.2 --strict", "gregale deploy check --project --json", "gregale deploy check --project --atomic --verify", "gregale deploy check --project --project-slug shop --from staging --env production --sync-config --verify"}, Flags: []cliFlag{
		{Name: "project", Short: "check the complete project's release prerequisites", Bool: true},
		{Name: "image", Short: "without --project: inspect this Linux/amd64 image without downloading layers", Value: "REF"},
		{Name: "registry-user", Short: "without --project: registry username; requires --registry-password-stdin", Value: "USER"},
		{Name: "registry-password-stdin", Short: "without --project: read the registry password or token from stdin", Bool: true},
		{Name: "docker-config", Short: "without --project: with --image, use the credentials `docker login` stored for the image's registry, from this config.json or its directory", Value: "PATH"},
		{Name: "boot", Short: "without --project: with --image, also run the image with local Docker and check it starts, answers GET / on 0.0.0.0:$PORT (gRPC health with --healthcheck-grpc) and stays up", Bool: true},
		{Name: "env-file", Short: "without --project: with --boot, pass KEY=VALUE lines from this file to the container", Value: "FILE"},
		{Name: "ram", Short: "without --project: with --boot, the container's memory limit in MB (default: --app's RAM, else your plan's default for a new app)", Value: "MB"},
		{Name: "healthcheck-path", Short: "without --project: with --boot, probe this readiness path instead of / and require 2xx", Value: "PATH"},
		{Name: "healthcheck-grpc", Short: "without --project: with --boot, probe standard gRPC health on $PORT and require SERVING"},
		{Name: "healthcheck-grpc-service", Short: "without --project: with --healthcheck-grpc, the service name to check (default: the whole server)", Value: "NAME"},
		{Name: "execution-mode", Short: "without --project: with --boot, the app's lifecycle mode (request|service|worker|job); a worker must keep running and a job exit 0, with no HTTP check", Value: "MODE"},
		{Name: "strict", Short: "without --project: exit 1 on warnings", Bool: true},
		{Name: "app", Short: "without --project: app whose env and secret names count as declared (defaults to linked context)", Value: "SLUG"},
		{Name: "project-slug", Short: "with --project: project slug (defaults to linked context or selected directory)", Value: "SLUG"},
		{Name: "path", Short: "selected source directory", Value: "DIR"},
		{Name: "source", Short: "with --project: local source policy (default auto)", Value: "MODE", ClosedSet: []string{"auto", "head", "worktree"}},
		{Name: "worktree", Short: "with --project: check local working tree changes", Bool: true},
		{Name: "environment", Short: "with --project: destination environment (default production)", Value: "ENV"},
		{Name: "from", Short: "with --project: source environment for a promotion check", Value: "ENV"},
		{Name: "expected-state", Short: "with --project: compare a previous check's state hash", Value: "SHA256"},
		{Name: "atomic", Short: "with --project: check atomic source release prerequisites", Bool: true},
		{Name: "add-services", Short: "with --project: check HTTP service addition prerequisites", Bool: true},
		{Name: "verify", Short: "with --project: check critical health verification prerequisites", Bool: true},
		{Name: "workers", Short: "with --project: check push worker release prerequisites", Bool: true},
		{Name: "worker-health", Short: "with --project: require worker delivery health during deployment", Bool: true},
		{Name: "migrate", Short: "with --project: check one backward-compatible migration", Bool: true},
		{Name: "progressive", Short: "with --project: check progressive rollout prerequisites", Bool: true},
		{Name: "stabilize", Short: "with --project: check post-success monitoring prerequisites", Bool: true},
		{Name: "sync-config", Short: "with --project: check synchronized promotion configuration", Bool: true},
		{Name: "config-file", Short: "with --project: proposed non-secret paired configuration", Value: "PATH"},
		{Name: "secrets-file", Short: "with --project: proposed secret input; only key names leave this machine", Value: "PATH"},
	}}
}
