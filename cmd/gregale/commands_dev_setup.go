package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/markers"
	"gopkg.in/yaml.v3"
)

// devSetupReceipt is the local plan produced by `gregale dev setup`.
// Optional --save records its local write in SavedConfig. It contains paths,
// filenames, counts and safe resource
// plans: config files are validated but secret values never enter the receipt.
type devSetupReceipt struct {
	Buckets                 []api.DevBucketRequest `json:"buckets,omitempty"`
	Version                 int                    `json:"version"`
	Path                    string                 `json:"path"`
	Project                 string                 `json:"project"`
	Class                   string                 `json:"class"`
	Framework               string                 `json:"framework,omitempty"`
	FrameworkVersion        string                 `json:"framework_version,omitempty"`
	Runtime                 string                 `json:"runtime,omitempty"`
	Handler                 string                 `json:"handler,omitempty"`
	SourceMarkers           []string               `json:"source_markers,omitempty"`
	DependencyFiles         []string               `json:"dependency_files,omitempty"`
	EnvFile                 string                 `json:"env_file,omitempty"`
	EnvKeyCount             int                    `json:"env_key_count,omitempty"`
	ServiceOverridesFile    string                 `json:"service_overrides_file,omitempty"`
	ServiceOverrideKeyCount int                    `json:"service_override_key_count,omitempty"`
	TTL                     string                 `json:"ttl"`
	Hosting                 *devSetupHosting       `json:"hosting,omitempty"`
	Authenticated           bool                   `json:"authenticated"`
	Ready                   bool                   `json:"ready"`
	Next                    []string               `json:"next"`
	StartCommand            []string               `json:"start_command,omitempty"`
	Warnings                []string               `json:"warnings,omitempty"`
	ConfigPresent           bool                   `json:"config_present"`
	Doctor                  *devSetupDoctorSummary `json:"doctor,omitempty"`
	Configuration           *devConfiguration      `json:"configuration,omitempty"`
	SavedConfig             *devSetupSavedConfig   `json:"saved_config,omitempty"`
	Development             *devModeSelection      `json:"development,omitempty"`
}

type devSetupHosting struct {
	Start  string `json:"start,omitempty"`
	Port   int    `json:"port,omitempty"`
	Health string `json:"health,omitempty"`
}

// devSetupDoctorSummary keeps setup useful as a single first-run command
// without duplicating the full `gregale doctor` prose. The checks are the
// existing local checks, and are included in JSON for IDEs and CI.
type devSetupDoctorSummary struct {
	Checks   []doctorCheck `json:"checks"`
	Warnings int           `json:"warnings"`
	Errors   int           `json:"errors"`
}

const devSetupUsage = "usage: gregale dev setup [--path DIR] [--name PROJECT] [--env-file PATH] [--service-override-file PATH] [--bucket NAME] [--start] [--save [--dry-run]] [--once] [--no-logs] [--open] [--postgres [--postgres-region REGION | --postgres-from DATABASE]] [--ttl DURATION]"

// cmdDevSetup prepares the first developer environment without making a
// remote mutation. --start hands the validated, exact plan to cmdDev, which
// owns authentication, provisioning, readiness, logs, and the watch loop.
func cmdDevSetup(args []string) int {
	fs := newFlagSet("dev setup", flag.ContinueOnError)
	sourcePath := fs.String("path", "", "source directory (relative to the current directory)")
	name := fs.String("name", "", "developer-session project name (default: selected source directory)")
	envFile := fs.String("env-file", "", "validate and sync KEY=VALUE entries as developer secrets")
	serviceOverrideFile := fs.String("service-override-file", "", "validate and sync service URLs as developer secrets")
	start := fs.Bool("start", false, "start the developer environment after preflight")
	save := fs.Bool("save", false, "save portable developer defaults in gregale.yaml")
	dryRun := fs.Bool("dry-run", false, "preview saved developer defaults; requires --save")
	once := fs.Bool("once", false, "start, sync once, and exit")
	noLogs := fs.Bool("no-logs", false, "do not attach the live runtime log stream when starting")
	open := fs.Bool("open", false, "open the developer environment URL after the first live sync")
	var bucketNames devBucketNames
	fs.Var(&bucketNames, "bucket", "provision a private workspace bucket when starting; repeatable")
	withPostgres := fs.Bool("postgres", false, "provision an isolated PostgreSQL database when starting")
	postgresRegion := fs.String("postgres-region", "", "managed PostgreSQL region (default: platform default)")
	postgresFrom := fs.String("postgres-from", "", "start the developer database as a copy of this managed database (implies --postgres)")
	ttl := fs.String("ttl", "", "keep the environment this long after the latest sync, e.g. 72h (default 24h; plan maximum applies)")
	if err := fs.Parse(args); err != nil {
		PrintUsage(osStderr, devSetupUsage, "dev")
		return 1
	}
	if fs.NArg() != 0 {
		PrintUsage(osStderr, devSetupUsage, "dev")
		return 1
	}
	explicitFlags := flagSetWasSet(fs)
	if *dryRun && (!*save || *start) {
		return printErr("Invalid flags", errors.New("--dry-run requires --save and cannot be combined with --start"))
	}
	if *once && !*start {
		return printErr("Invalid flags", errors.New("--once requires --start"))
	}
	if *noLogs && !*start {
		return printErr("Invalid flags", errors.New("--no-logs requires --start"))
	}
	if *open && !*start {
		return printErr("Invalid flags", errors.New("--open requires --start"))
	}
	cwd, err := os.Getwd()
	if err != nil {
		return printErr("Could not read current directory", err)
	}
	sourceDir, err := resolveDeploySourceDir(cwd, *sourcePath)
	if err != nil {
		return printErr("Invalid developer source", err)
	}
	var linkedContext localProjectContext
	linkedErr := errProjectContextNotFound
	if *name == "" {
		linkedContext, _, linkedErr = targetProjectContext(sourceDir)
		if linkedErr != nil && !errors.Is(linkedErr, errProjectContextNotFound) {
			return printErr("Could not read local project context", linkedErr)
		}
	}
	manifest, err := loadDevManifest(sourceDir)
	if err != nil {
		return printErr("Invalid developer manifest", err)
	}
	applyDevManifestDefaults(manifest, explicitFlags, sourceDir, envFile, serviceOverrideFile, withPostgres, postgresRegion, ttl)
	if err := resolveDevPostgresFrom(manifest, explicitFlags, postgresFrom, withPostgres, postgresRegion); err != nil {
		return printErr("Invalid flags", err)
	}
	if !*withPostgres && *postgresRegion != "" {
		return printErr("Invalid flags", errors.New("--postgres-region requires --postgres"))
	}
	buckets, err := resolveDevBuckets(manifest, bucketNames, explicitFlags["bucket"])
	if err != nil {
		return printErr("Invalid developer buckets", err)
	}
	lease, err := resolveDevTTL(*ttl)
	if err != nil {
		return printErr("Invalid --ttl", err)
	}
	envFilePath, envKeyCount, err := resolveSetupEnvFile(cwd, *envFile)
	if err != nil {
		return printErr("Invalid developer env file", err)
	}
	serviceOverrideFilePath, serviceOverrideKeyCount, err := resolveSetupServiceOverrideFile(cwd, *serviceOverrideFile)
	if err != nil {
		return printErr("Invalid developer service override file", err)
	}
	if envFilePath != "" && envFilePath == serviceOverrideFilePath {
		return printErr("Invalid flags", errors.New("--env-file and --service-override-file must point to different files"))
	}
	if *withPostgres && serviceOverrideFilePath != "" {
		pairs, _, readErr := readDevServiceOverrideFile(serviceOverrideFilePath)
		if readErr != nil {
			return printErr("Invalid developer service override file", readErr)
		}
		if serviceOverrideContainsKey(pairs, "DATABASE_URL") {
			return printErr("Invalid flags", errors.New("--postgres cannot be combined with DATABASE_URL in --service-override-file"))
		}
	}
	if *withPostgres && envFilePath != "" {
		if pairs, _, readErr := readDevEnvFileEntries(envFilePath); readErr == nil && serviceOverrideContainsKey(pairs, "DATABASE_URL") {
			return printErr("Invalid flags", fmt.Errorf("--postgres provides DATABASE_URL; remove it from --env-file %s, or drop --postgres to use your own database", filepath.Base(envFilePath)))
		}
	}

	project := *name
	if project == "" {
		if linkedErr == nil {
			if linkedContext.App == "" {
				return printErr("No app selected", fmt.Errorf("linked project %q has multiple or no workloads; pass --name or relink with --app <slug>", linkedContext.Project))
			}
			project = linkedContext.App
		} else {
			project = sanitizeSlug(filepath.Base(sourceDir))
		}
	}
	if project != sanitizeSlug(project) || len(project) < 3 || len(project) > 40 {
		return printErr("Invalid --name", fmt.Errorf("use 3–40 lowercase letters, digits, and hyphens"))
	}

	config, err := resolveDevSetupSource(sourceDir)
	if err != nil {
		return printErr("Could not prepare developer setup", err)
	}
	configuration, err := loadDevConfiguration(sourceDir, envFilePath, serviceOverrideFilePath, *withPostgres, buckets)
	if err != nil {
		return printErr("Invalid developer configuration", err)
	}
	receipt := buildDevSetupReceipt(cwd, sourceDir, project, config, envFilePath, envKeyCount, serviceOverrideFilePath, serviceOverrideKeyCount, *start, *once, *noLogs, *open, *withPostgres, *postgresRegion, lease, configuration.evaluate(nil))
	mode, err := resolveDevMode(sourceDir, config, manifest, nil, false, "")
	if err != nil {
		return printErr("Invalid developer mode", err)
	}
	receipt.Development = &mode

	receipt.Buckets = buckets
	if *postgresFrom != "" {
		receipt.StartCommand = append(receipt.StartCommand, "--postgres-from", *postgresFrom)
	}
	receipt.StartCommand = appendDevBucketArgs(receipt.StartCommand, bucketNames)
	receipt.StartCommand = devSetupPreserveExplicitArgs(receipt.StartCommand, fs)
	devArgs := receipt.StartCommand[2:]
	receipt.Next = devSetupNextSteps(receipt, *start)
	receipt.StartCommand = devSetupProfileArgs(receipt.StartCommand)

	if !receipt.Authenticated {
		receipt.Warnings = append(receipt.Warnings, fmt.Sprintf("not logged in; run `%s` before starting", receipt.Next[0]))
	}
	if receipt.Doctor != nil && receipt.Doctor.Errors > 0 {
		receipt.Ready = false
		receipt.Warnings = append(receipt.Warnings, "local source checks found errors; fix them before starting")
	}
	if *save && receipt.Doctor.Errors == 0 {
		receipt.SavedConfig, err = saveDevSetup(receipt, *withPostgres, *postgresRegion, *postgresFrom, *dryRun)
		if err != nil {
			return printErr("Could not save developer setup", err)
		}
		if explicitFlags["name"] {
			receipt.Warnings = append(receipt.Warnings, "--name selects this local developer session; teammates can choose their own session name")
		}
	}
	localSaveReady := *save && !*start && receipt.Doctor.Errors == 0
	canVerifyAtStart := *start && receipt.Authenticated && receipt.Doctor.Errors == 0

	if jsonOutput {
		if *start {
			if err := writeNDJSON([]devSetupReceipt{receipt}); err != nil {
				return jsonOut(err)
			}
		} else if err := writeJSON(receipt); err != nil {
			return jsonOut(err)
		}
		if !receipt.Ready && !localSaveReady && !canVerifyAtStart {
			return 1
		}
		if *start {
			return cmdDev(devArgs)
		}
		return 0
	}

	renderDevSetup(osStdout, osStderr, receipt)
	if receipt.SavedConfig != nil {
		action := "Saved"
		if *dryRun {
			action = "Would save"
		}
		PrintProgress(osStdout, "%s portable developer defaults in %s", action, receipt.SavedConfig.Path)
		data, _ := yaml.Marshal(receipt.SavedConfig.Values)
		_, _ = fmt.Fprint(osStdout, string(data))
	}
	if !receipt.Ready && !localSaveReady && !canVerifyAtStart {
		return 1
	}
	if !*start {
		return 0
	}
	PrintProgress(osStdout, "Starting the developer environment")
	return cmdDev(devArgs)
}

func resolveDevSetupSource(sourceDir string) (devSourceConfig, error) {
	manifest, present, err := gregalemanifest.Load(sourceDir)
	if err != nil {
		return devSourceConfig{}, err
	}
	if present {
		if err := manifest.Validate(); err != nil {
			return devSourceConfig{}, fmt.Errorf("gregale.yaml: %w", err)
		}
	}
	return resolveDevSourceConfig(sourceDir)
}

func resolveSetupEnvFile(cwd, raw string) (string, int, error) {
	if raw == "" {
		return "", 0, nil
	}
	path, err := resolveDevEnvFilePath(cwd, raw)
	if err != nil {
		return "", 0, err
	}
	pairs, _, err := readDevEnvFile(path)
	if err != nil {
		return "", 0, err
	}
	return path, len(pairs), nil
}

func resolveSetupServiceOverrideFile(cwd, raw string) (string, int, error) {
	if raw == "" {
		return "", 0, nil
	}
	path, err := resolveDevEnvFilePath(cwd, raw)
	if err != nil {
		return "", 0, err
	}
	pairs, _, err := readDevServiceOverrideFile(path)
	if err != nil {
		return "", 0, err
	}
	return path, len(pairs), nil
}

func buildDevSetupReceipt(cwd, sourceDir, project string, config devSourceConfig, envFile string, envKeyCount int, serviceOverrideFile string, serviceOverrideKeyCount int, start, once, noLogs, open, postgres bool, postgresRegion string, lease time.Duration, configuration ...*devConfiguration) devSetupReceipt {
	receipt := devSetupReceipt{
		Version:                 1,
		Path:                    sourceDir,
		Project:                 project,
		Class:                   devSetupShapeName(config.shape),
		Runtime:                 config.runtime,
		Handler:                 config.handler,
		EnvFile:                 envFile,
		EnvKeyCount:             envKeyCount,
		ServiceOverridesFile:    serviceOverrideFile,
		ServiceOverrideKeyCount: serviceOverrideKeyCount,
		TTL:                     formatDevLease(lease),
		Authenticated:           strings.TrimSpace(loadToken()) != "",
		ConfigPresent:           false,
	}
	if receipt.Class == "app" {
		receipt.Framework = string(detectFramework(sourceDir))
		receipt.FrameworkVersion = detectFrameworkVersion(sourceDir, framework(receipt.Framework))
	}
	receipt.SourceMarkers = devSetupSourceMarkers(sourceDir)
	receipt.DependencyFiles = devSetupDependencyFiles(sourceDir)
	if manifest, present, err := gregalemanifest.Load(sourceDir); err == nil && present {
		receipt.ConfigPresent = true
		if manifest.Hosting != nil {
			receipt.Hosting = &devSetupHosting{Start: manifest.Hosting.Start, Port: manifest.Hosting.Port, Health: manifest.Hosting.Health}
		}
	}
	receipt.StartCommand = devSetupDevArgsForDisplay(cwd, sourceDir, project, envFile, serviceOverrideFile, once, noLogs, open, postgres, postgresRegion, lease)
	if len(configuration) > 0 {
		receipt.Configuration = configuration[0]
	}
	receipt.Doctor = buildDevSetupDoctorSummary(sourceDir, config.shape, receipt.Configuration)
	receipt.Ready = receipt.Authenticated && receipt.Doctor.Errors == 0
	if receipt.Configuration != nil {
		receipt.Ready = receipt.Ready && receipt.Configuration.ready()
	}
	return receipt
}

func devSetupShapeName(s shape) string {
	if s == shapeFunction {
		return "function"
	}
	return "app"
}

func buildDevSetupDoctorSummary(sourceDir string, deploymentShape shape, configuration *devConfiguration) *devSetupDoctorSummary {
	report := runDoctorChecksForShape(sourceDir, deploymentShape)
	if configuration != nil {
		setStartConfigurationCheck(&report, configuration.doctorCheck())
	}
	summary := &devSetupDoctorSummary{Checks: report.Checks}
	for _, check := range report.Checks {
		switch check.Status {
		case "error":
			summary.Errors++
		case "warn":
			summary.Warnings++
		}
	}
	return summary
}

func devSetupSourceMarkers(sourceDir string) []string {
	entries, err := os.ReadDir(sourceDir)
	if err != nil {
		return nil
	}
	found := make([]string, 0)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := strings.ToLower(entry.Name())
		if markers.IsAppMarker(name) || functionHandlerFiles[name] {
			found = append(found, entry.Name())
		}
	}
	sort.Strings(found)
	return found
}

func devSetupDependencyFiles(sourceDir string) []string {
	candidates := []string{
		"package.json", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb",
		"requirements.txt", "pyproject.toml", "Pipfile", "Pipfile.lock", "poetry.lock", "uv.lock",
		"go.mod", "go.sum", "Dockerfile",
	}
	files := make([]string, 0)
	for _, name := range candidates {
		info, err := os.Stat(filepath.Join(sourceDir, name))
		if err == nil && info.Mode().IsRegular() {
			files = append(files, name)
		}
	}
	return files
}

func devSetupNextSteps(receipt devSetupReceipt, start bool) []string {
	// Reuse the effective dev options, including manifest defaults and buckets,
	// before adding the selected connection profile to either command.
	retry := append([]string{"gregale", "dev", "setup", "--start"}, receipt.StartCommand[2:]...)
	retryCommand := devSetupShellCommand(devSetupProfileArgs(retry))
	if !receipt.Authenticated {
		login := devSetupShellCommand(devSetupProfileArgs([]string{"gregale", "login"}))
		return []string{login, retryCommand}
	}
	if receipt.Doctor.Errors > 0 {
		return []string{"fix the local source check errors above", retryCommand}
	}
	if start {
		return nil
	}
	return []string{devSetupShellCommand(devSetupProfileArgs(receipt.StartCommand))}
}

func devSetupProfileArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}
	if profile := currentProfile(); profile != "default" || profileOverride != "" {
		return append([]string{args[0], "--profile", profile}, args[1:]...)
	}
	return args
}

// Keep explicit empty/false values and selectors that the concise display
// omits. Dropping them would re-enable manifest or linked-project defaults.
func devSetupPreserveExplicitArgs(args []string, fs *flag.FlagSet) []string {
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "path", "name", "env-file", "service-override-file", "postgres", "postgres-region", "postgres-from":
			if slices.Contains(args, "--"+f.Name) {
				return
			}
			if f.Name == "postgres" {
				args = append(args, "--postgres="+f.Value.String())
			} else {
				args = append(args, "--"+f.Name, f.Value.String())
			}
		}
	})
	return args
}

func devSetupDevArgsForDisplay(cwd, sourceDir, project, envFile, serviceOverrideFile string, once, noLogs, open, postgres bool, postgresRegion string, lease time.Duration) []string {
	args := []string{"gregale", "dev"}
	rel, err := filepath.Rel(cwd, sourceDir)
	if err == nil && rel != "." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." {
		args = append(args, "--path", filepath.ToSlash(rel))
	} else if sourceDir != cwd {
		args = append(args, "--path", sourceDir)
	}
	if project != sanitizeSlug(filepath.Base(cwd)) || sourceDir != cwd {
		args = append(args, "--name", project)
	}
	if envFile != "" {
		envRel, relErr := filepath.Rel(cwd, envFile)
		if relErr == nil && !strings.HasPrefix(envRel, ".."+string(filepath.Separator)) {
			envFile = filepath.ToSlash(envRel)
		}
		args = append(args, "--env-file", envFile)
	}
	if serviceOverrideFile != "" {
		overrideRel, relErr := filepath.Rel(cwd, serviceOverrideFile)
		if relErr == nil && !strings.HasPrefix(overrideRel, ".."+string(filepath.Separator)) {
			serviceOverrideFile = filepath.ToSlash(overrideRel)
		}
		args = append(args, "--service-override-file", serviceOverrideFile)
	}
	if once {
		args = append(args, "--once")
	}
	if noLogs {
		args = append(args, "--no-logs")
	}
	if open {
		args = append(args, "--open")
	}
	if postgres {
		args = append(args, "--postgres")
		if postgresRegion != "" {
			args = append(args, "--postgres-region", postgresRegion)
		}
	}
	if lease > 0 {
		args = append(args, "--ttl", formatDevLease(lease))
	}
	return args
}

func devSetupShellCommand(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = recoveryArgument(arg)
	}
	return strings.Join(quoted, " ")
}

func renderDevSetup(stdout, stderr io.Writer, receipt devSetupReceipt) {
	if receipt.Ready {
		PrintOK(stdout, "Developer setup ready: %s", receipt.Project)
	} else {
		PrintWarn(stdout, "Developer setup needs attention: %s", receipt.Project)
	}
	PrintProgress(stdout, "source: %s", receipt.Path)
	detected := receipt.Class
	if receipt.Framework != "" {
		detected += " / " + receipt.Framework
	}
	if receipt.Runtime != "" {
		detected += " / " + receipt.Runtime
	}
	PrintProgress(stdout, "detected: %s", detected)
	if receipt.Configuration != nil {
		receipt.Configuration.render(stdout)
	}
	if receipt.Development != nil {
		receipt.Development.render(stdout)
		if receipt.Development.Mode == "watch" {
			PrintProgress(stdout, "Watch-mode RAM and access requirements are checked when starting.")
		}
	}
	if len(receipt.DependencyFiles) > 0 {
		PrintProgress(stdout, "dependency inputs: %s", strings.Join(receipt.DependencyFiles, ", "))
	}
	if receipt.EnvFile != "" {
		PrintProgress(stdout, "env file: %s (%d keys; values hidden)", receipt.EnvFile, receipt.EnvKeyCount)
	} else {
		PrintProgress(stdout, "env file: none selected (use --env-file .env.dev to opt in)")
	}
	if receipt.ServiceOverridesFile != "" {
		PrintProgress(stdout, "service overrides: %s (%d URLs; values hidden)", receipt.ServiceOverridesFile, receipt.ServiceOverrideKeyCount)
	} else {
		PrintProgress(stdout, "service overrides: none selected (use --service-override-file .env.services.local to opt in)")
	}
	PrintProgress(stdout, "lease: %s after each sync (use --ttl or dev.ttl to change; plan maximum applies)", receipt.TTL)
	if receipt.Hosting != nil && (receipt.Hosting.Port != 0 || receipt.Hosting.Health != "" || receipt.Hosting.Start != "") {
		PrintProgress(stdout, "hosting overrides: start=%q port=%d health=%s", receipt.Hosting.Start, receipt.Hosting.Port, receipt.Hosting.Health)
	}
	if !receipt.Authenticated {
		PrintWarn(stderr, "not logged in; run `%s` before starting", receipt.Next[0])
	}
	if receipt.Doctor.Errors > 0 {
		PrintWarn(stderr, "local source checks: %d error(s), %d warning(s)", receipt.Doctor.Errors, receipt.Doctor.Warnings)
	}
	if len(receipt.Next) > 0 {
		PrintProgress(stdout, "Next:")
		for _, step := range receipt.Next {
			_, _ = fmt.Fprintf(stdout, "  %s\n", step)
		}
	}
}
