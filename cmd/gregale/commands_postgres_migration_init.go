package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

type postgresMigrationInitOptions struct {
	app, root, database, seedFile, smokeFile string
	trafficReadFile, trafficWriteFile        string
	apply                                    bool
}

type postgresMigrationInitDatabase struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type postgresMigrationInitFile struct {
	Path   string `json:"path"`
	Action string `json:"action"`
}

type postgresMigrationInitReport struct {
	App        string                          `json:"app"`
	Root       string                          `json:"root"`
	Status     string                          `json:"status"`
	Database   *postgresMigrationInitDatabase  `json:"database,omitempty"`
	Config     *postgresrehearsal.PRConfig     `json:"config,omitempty"`
	Candidates []postgresMigrationInitDatabase `json:"candidates,omitempty"`
	Files      []postgresMigrationInitFile     `json:"files"`
	Findings   []postgresrehearsal.PRFinding   `json:"findings"`
	NextAction string                          `json:"next_action"`
}

type postgresMigrationInitClient interface {
	appPostgresBindingLister
	GetManagedPostgresBinding(context.Context, string) (api.ManagedPostgresBinding, error)
}

func cmdPostgresMigrationInit(args []string) int {
	fs := newFlagSet("postgres migration init", flag.ContinueOnError)
	var opts postgresMigrationInitOptions
	fs.StringVar(&opts.app, "app", "", "app with the default migration binding")
	fs.StringVar(&opts.root, "root", ".", "app source directory relative to the Git repository root")
	fs.StringVar(&opts.database, "database", "", "bound database name or ID")
	fs.StringVar(&opts.seedFile, "seed-file", "", "local SQL file with synthetic fixtures")
	fs.StringVar(&opts.smokeFile, "smoke-file", "", "local SQL file with an app-specific boolean assertion")
	fs.StringVar(&opts.trafficReadFile, "traffic-read-file", "", "local SQL file with one SELECT for the traffic rehearsal")
	fs.StringVar(&opts.trafficWriteFile, "traffic-write-file", "", "local SQL file with one INSERT, UPDATE, or DELETE for the traffic rehearsal")
	fs.BoolVar(&opts.apply, "apply", false, "create the planned files in the checkout")
	dryRun := fs.Bool("dry-run", false, "preview the setup (default)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if !api.ValidAppSlug(opts.app) || opts.root == "" || *dryRun && opts.apply || fs.NArg() != 0 {
		PrintUsage(osStderr, "usage: gregale postgres migration init --app SLUG [--root DIR] [--database REF] [--seed-file FILE] [--smoke-file FILE] [--traffic-read-file FILE --traffic-write-file FILE] [--dry-run | --apply]", "postgres")
		return 1
	}
	opts.root = path.Clean(opts.root)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	report := initPostgresMigration(ctx, client, opts)
	if jsonOutput {
		if exit := jsonOut(json.NewEncoder(osStdout).Encode(report)); exit != 0 {
			return exit
		}
	} else {
		printPostgresMigrationInit(report)
	}
	if report.Status == "blocked" || opts.apply && report.Status != "applied" {
		return 1
	}
	return 0
}

func printPostgresMigrationInit(report postgresMigrationInitReport) {
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL rehearsal setup for %s: %s\nSource directory: %q\n", report.App, report.Status, report.Root)
	if report.Database != nil {
		_, _ = fmt.Fprintf(osStdout, "Database: %q (%s)\n", report.Database.Name, report.Database.ID)
	}
	for _, candidate := range report.Candidates {
		_, _ = fmt.Fprintf(osStdout, "  Database option: %q (%s)\n", candidate.Name, candidate.ID)
	}
	for _, file := range report.Files {
		_, _ = fmt.Fprintf(osStdout, "  %s %q\n", file.Action, file.Path)
	}
	for _, finding := range report.Findings {
		_, _ = fmt.Fprintf(osStdout, "%s", finding.Code)
		if finding.Path != "" {
			_, _ = fmt.Fprintf(osStdout, " (%q)", finding.Path)
		}
		_, _ = fmt.Fprintf(osStdout, ": %s\n", finding.NextAction)
	}
	_, _ = fmt.Fprintln(osStdout, report.NextAction)
}

func (r *postgresMigrationInitReport) addIssue(status, code, file, action string) {
	if status == "blocked" || r.Status == "ready" {
		r.Status = status
		r.NextAction = action
	}
	if file != "" {
		file = path.Join(r.Root, file)
	}
	r.Findings = append(r.Findings, postgresrehearsal.PRFinding{Code: code, Path: file, NextAction: action})
}

func initPostgresMigration(ctx context.Context, client postgresMigrationInitClient, opts postgresMigrationInitOptions) postgresMigrationInitReport {
	report := postgresMigrationInitReport{App: opts.app, Root: opts.root, Status: "ready",
		Files: []postgresMigrationInitFile{}, Findings: []postgresrehearsal.PRFinding{},
		NextAction: "Review the file actions, then rerun with --apply and the same inputs."}
	root, err := openPostgresMigrationInitRoot(opts.root)
	if err != nil {
		report.addIssue("blocked", "invalid_app_root", "", "Run from a Git checkout and choose an existing repository-relative app directory with --root.")
		return report
	}
	defer func() { _ = root.Close() }()

	configPath := postgresrehearsal.PRConfigPath
	existingConfig, err := readPostgresMigrationInitFile(root, configPath)
	var configuredID string
	if err == nil {
		config, err := postgresrehearsal.ParsePRConfig(existingConfig)
		if err != nil || !postgresrehearsal.ValidRunID(config.SourceDatabaseID) {
			report.addIssue("blocked", "invalid_rehearsal_config", configPath, "Review the existing rehearsal config and set source_database_id to the chosen database UUID.")
			return report
		}
		configuredID = config.SourceDatabaseID
	} else if !errors.Is(err, os.ErrNotExist) {
		report.addIssue("blocked", "rehearsal_config_unreadable", configPath, "Use a regular rehearsal config file inside the app directory.")
		return report
	}

	ref := strings.TrimSpace(opts.database)
	if ref == "" {
		ref = configuredID
	}
	databases, err := postgresMigrationInitDatabases(ctx, client, opts.app, ref)
	if err != nil {
		report.addIssue("blocked", "migration_bindings_unavailable", "", "Check app access and postgres:read, then refresh the app's PostgreSQL bindings and retry.")
		return report
	}
	switch len(databases) {
	case 0:
		report.addIssue("blocked", "migration_binding_required", "", "Choose a database with a ready migration binding in the app's default environment.")
		return report
	case 1:
		report.Database = &databases[0]
	default:
		report.Candidates = databases
		report.addIssue("blocked", "migration_database_ambiguous", "", "Select one of the listed databases with --database.")
		return report
	}
	if configuredID != "" && configuredID != report.Database.ID {
		report.addIssue("blocked", "rehearsal_config_conflict", configPath, "The existing rehearsal config selects another database. Review the selection before editing the config.")
		return report
	}

	report.Config = &postgresrehearsal.PRConfig{SourceDatabaseID: report.Database.ID}
	config := existingConfig
	if configuredID == "" {
		encoded, _ := json.Marshal(report.Config)
		config = append(encoded, '\n')
	}
	files := []postgresMigrationInitInput{
		{name: postgresrehearsal.PRFixturePath, source: opts.seedFile, flag: "--seed-file"},
		{name: postgresrehearsal.PRSmokePath, source: opts.smokeFile, flag: "--smoke-file"},
	}
	for i := range files {
		files[i].inspect(root, &report)
	}
	if traffic := inspectPostgresMigrationInitTraffic(root, opts.trafficReadFile, opts.trafficWriteFile, &report); traffic != nil {
		files = append(files, *traffic)
	}
	configFile := postgresMigrationInitInput{name: configPath, contents: config, action: "create"}
	if configuredID != "" {
		configFile.action = "reuse"
	}
	files = append(files, configFile)
	var inputBytes int
	for _, file := range files {
		inputBytes += len(file.contents)
	}
	if inputBytes > postgresrehearsal.MaxPlanSQLBytes {
		report.addIssue("blocked", "rehearsal_inputs_too_large", "", "Keep the rehearsal configuration, seed, smoke, workload and migrations within the rehearsal input limit of 256 KiB.")
	}
	if opts.apply && report.Status == "ready" {
		applyPostgresMigrationInit(ctx, root, files, &report)
	}
	for _, file := range files {
		report.Files = append(report.Files, postgresMigrationInitFile{Path: path.Join(opts.root, file.name), Action: file.action})
	}
	return report
}

func postgresMigrationInitDatabases(ctx context.Context, client postgresMigrationInitClient, app, ref string) ([]postgresMigrationInitDatabase, error) {
	inventory, err := client.ListAppPostgresBindings(ctx, app)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var matches []postgresMigrationInitDatabase
	byID := postgresrehearsal.ValidRunID(ref)
	for _, item := range inventory.Items {
		if !readyDefaultMigrationBinding(item.Scope, item.Access, item.State) ||
			ref != "" && !byID && ref != item.Database {
			continue
		}
		binding, err := client.GetManagedPostgresBinding(ctx, item.ID)
		if err != nil {
			return nil, err
		}
		if item.ID == "" || binding.ID != item.ID || !postgresrehearsal.ValidRunID(binding.DatabaseID) ||
			!readyDefaultMigrationBinding(binding.Scope, binding.Access, binding.State) {
			return nil, errors.New("binding changed during discovery")
		}
		if byID && ref != binding.DatabaseID || seen[binding.DatabaseID] {
			continue
		}
		seen[binding.DatabaseID] = true
		matches = append(matches, postgresMigrationInitDatabase{ID: binding.DatabaseID, Name: item.Database})
	}
	slices.SortFunc(matches, func(a, b postgresMigrationInitDatabase) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return matches, nil
}

func readyDefaultMigrationBinding(scope, access, state string) bool {
	return scope == api.DefaultEnvScope && access == "migration" && state == "ready"
}
