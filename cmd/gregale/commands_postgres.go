package main

// Customer-facing managed PostgreSQL commands. These handlers intentionally
// use only the provider-neutral SDK DTOs: credentials and connection URLs are
// never returned by the API and therefore can never leak into CLI output.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgres(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale postgres <list|capabilities|usage|create|get|status|doctor|incident|capacity|schema|migration|wait|delete|recover|resize|resize-status|compute-policy|compute-policy-status|suspend-timeout|app-wake|activity|restore|branch|bindings|attach|connect|cutover|live>", "postgres")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdPostgresList(args[1:])
	case "capabilities":
		return cmdPostgresCapabilities(args[1:])
	case "usage":
		return cmdPostgresUsage(args[1:])
	case "overage":
		return cmdPostgresOverage(args[1:])
	case subCreate:
		return cmdPostgresCreate(args[1:])
	case subGet:
		return cmdPostgresGet(args[1:])
	case subStatus:
		return postgresConditions.status(args[1:])
	case "diagnose":
		return cmdPostgresDiagnose(args[1:])
	case "sessions":
		return cmdPostgresSessions(args[1:])
	case "cancel-query":
		return cmdPostgresCancelQuery(args[1:])
	case "tables":
		return cmdPostgresTables(args[1:])
	case "autovacuum":
		return cmdPostgresAutovacuum(args[1:])
	case "extensions":
		return cmdPostgresExtensions(args[1:])
	case "errors":
		return cmdPostgresErrorHistory(args[1:])
	case "queries":
		return cmdPostgresQueries(args[1:])
	case "doctor":
		return cmdPostgresDoctor(args[1:])
	case "incident":
		return cmdPostgresIncident(args[1:])
	case "promotion-capture":
		return cmdPostgresPromotionCapture(args[1:])
	case "capacity":
		return cmdPostgresCapacity(args[1:])
	case "schema":
		return cmdPostgresSchema(args[1:])
	case "migration":
		return cmdPostgresMigration(args[1:])
	case subWait:
		return postgresConditions.wait(args[1:])
	case subLabel:
		return cmdPostgresLabel(args[1:])
	case "detach":
		return printErr("There is no postgres detach", errors.New("an app is detached by deleting its binding: find the ID with `gregale postgres bindings list DATABASE`, then run `gregale postgres bindings delete ID`"))
	case "delete":
		return cmdPostgresDelete(args[1:])
	case "recover", "undelete":
		// `restore` is point-in-time restore into a new database, so bringing
		// back a deleted one is `recover`; `undelete` is the API's word.
		return cmdPostgresUndelete(args[1:])
	case "previews":
		return cmdPostgresPreviews(args[1:])
	case "roles":
		return cmdPostgresRoles(args[1:])
	case "compute-policy":
		return cmdPostgresComputePolicy(args[1:])
	case "compute-policy-status":
		return cmdPostgresComputePolicyStatus(args[1:])
	case "app-wake":
		return cmdPostgresWakeWithApp(args[1:])
	case "activity":
		return cmdPostgresActivity(args[1:])
	case "suspend-timeout":
		return cmdPostgresSuspendTimeout(args[1:])
	case "resize":
		return cmdPostgresResize(args[1:])
	case "maintenance":
		return cmdPostgresMaintenance(args[1:])
	case "auto-grow":
		return cmdPostgresAutoGrow(args[1:])
	case "resize-status":
		return cmdPostgresResizeStatus(args[1:])
	// ADR-1027 major upgrades: a preview, callable but out of customer
	// help, completions and the CLI reference until launch (the API hides
	// it outside FAAS_MANAGED_POSTGRES_UPGRADE_ACCOUNTS).
	case "upgrade":
		return cmdPostgresUpgrade(args[1:])
	case "upgrade-status":
		return cmdPostgresUpgradeStatus(args[1:])
	case "upgrade-rehearsal":
		return cmdPostgresUpgradeRehearsal(args[1:])
	case "restore-drill":
		return cmdPostgresRestoreDrill(args[1:])
	case subRestore:
		return cmdPostgresRestore(args[1:])
	case "restore-switch":
		return cmdPostgresRestoreSwitchVerification(args[1:])
	case "recovery":
		return cmdPostgresRecovery(args[1:])
	case "rehearsal":
		return cmdPostgresRehearsal(args[1:])
	case "recovery-region":
		return cmdPostgresRecoveryRegion(args[1:])
	case "export":
		return cmdPostgresExport(args[1:])
	case "backup":
		return cmdPostgresBackup(args[1:])
	case "backup-schedule":
		return cmdPostgresBackupSchedule(args[1:])
	case "backup-schedule-issues":
		return cmdPostgresBackupScheduleIssues(args[1:])
	case "backup-schedule-recovery":
		return cmdPostgresBackupScheduleRecovery(args[1:])
	case "recovery-record":
		return cmdPostgresRecoveryRecord(args[1:])
	case "recovery-ci":
		return cmdPostgresRecoveryCI(args[1:])
	case "import":
		return cmdPostgresImport(args[1:])
	case "import-status":
		return cmdPostgresImportStatus(args[1:])
	case "migrate":
		return cmdPostgresMigrate(args[1:])
	case "restore-drill-run":
		return cmdPostgresRestoreDrillRun(args[1:])
	case "restore-drill-status":
		return cmdPostgresRestoreDrillStatus(args[1:])
	case "restore-drill-list":
		return cmdPostgresRestoreDrillList(args[1:])
	case "restore-drill-check":
		return cmdPostgresRestoreDrillCheck(args[1:])
	case "restore-drill-policy":
		return cmdPostgresRestoreDrillPolicyCommands(args[1:])
	case "restore-drill-schedule":
		return cmdPostgresRestoreDrillSchedule(args[1:])
	case "restore-drill-plan":
		return cmdPostgresRestoreDrillPlan(args[1:])
	case "branch":
		return cmdPostgresBranch(args[1:])
	case "cutover":
		return cmdPostgresCutover(args[1:])
	case "bindings":
		return cmdPostgresBindings(args[1:])
	case "attach", "bind":
		return cmdPostgresAttach(args[1:])
	case "connect":
		return cmdPostgresConnect(args[1:])
	case "sql", "query":
		return cmdPostgresSQL(args[1:])
	case "schema-run":
		return cmdPostgresSchemaRun(args[1:])
	case "live":
		return cmdPostgresLive(args[1:])
	default:
		printCommandValidation(os.Stderr, "unknown postgres subcommand %q\n", args[0])
		return unknownSubcommandChoices(os.Stderr, "postgres", nestedCliCommand("postgres"), args[0])
	}
}

// cmdPostgresAttach is the short, customer-facing path for connecting a
// logical database to an app. The lower-level `bindings create` command stays
// available for API-ID-oriented automation, while this command accepts the
// app slug and database name customers already use in their project.
func cmdPostgresAttach(args []string) int {
	args = normalizePostgresAttachArgs(args)
	fs := newFlagSet("postgres attach", flag.ContinueOnError)
	scope := fs.String("scope", "", "environment scope (defaults to linked project environment, otherwise default)")
	environmentKey := fs.String("env", "DATABASE_URL", "environment variable name (MIGRATION_DATABASE_URL with --access migration)")
	fs.Var(newStringAlias(environmentKey), "environment-key", "environment variable name")
	access := fs.String("access", "read_write", "backend-supported credential access")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	resolvedScope, resolveErr := resolveEnvironmentFlagOrContext(*scope)
	if resolveErr != nil {
		return printErr("Could not read local project context", resolveErr)
	}
	if resolvedScope == "" {
		resolvedScope = api.DefaultEnvScope
	}
	*scope = resolvedScope
	if invalidPostgresChoice("postgres attach", "access", *access) {
		return 1
	}
	// Prod hunt r95: migration credentials reach only the release task, so
	// defaulting them to DATABASE_URL left that key pending forever for the
	// running app. A migration binding gets its own key unless --env names one.
	migrationKeyDefaulted := *access == "migration" && !flagWasSet(fs, "env") && !flagWasSet(fs, "environment-key")
	if migrationKeyDefaulted {
		*environmentKey = postgresMigrationEnvKey
	}
	if fs.NArg() != 2 || strings.TrimSpace(fs.Arg(0)) == "" || strings.TrimSpace(fs.Arg(1)) == "" ||
		api.ValidateScope(*scope) != nil || api.ValidateEnvKey(*environmentKey) != nil || !postgresAccessOK(*access) {
		PrintUsage(os.Stderr, "usage: gregale postgres attach DATABASE APP_SLUG [--scope SCOPE] [--env KEY] [--access MODE]", "postgres")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	app, err := client.GetApp(context.Background(), fs.Arg(1))
	if err != nil {
		return printErr("Could not find app", err)
	}
	database, err := resolveManagedPostgresDatabase(context.Background(), client, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	bindingIsNew := postgresBindingIsNew(context.Background(), client, database.ID, app.ID, *scope, *environmentKey)
	binding, err := client.CreateManagedPostgresBinding(context.Background(), database.ID, api.CreateManagedPostgresBindingRequest{
		AppID: app.ID, Scope: *scope, EnvironmentKey: *environmentKey, Access: *access,
	})
	if err != nil {
		return printErr("Could not attach managed PostgreSQL database", err)
	}
	announcePostgresEgress(app)
	if migrationKeyDefaulted {
		// Code review of r95: say which key the release task reads, since
		// the default differs from the DATABASE_URL other bindings use.
		_, _ = fmt.Fprintf(osStderr, "Migration binding key: %s (the release task reads it; pass --env to name another).\n", postgresMigrationEnvKey)
	}
	if jsonOutput {
		return jsonOut(writeJSON(binding))
	}
	renderPostgresBinding(osStdout, binding)
	if binding.State == "ready" {
		_, _ = fmt.Fprintf(osStdout, "Attached %s to app %s as %s.\n", database.Name, app.Slug, binding.EnvironmentKey)
		if bindingIsNew {
			printPostgresBindingDelivery(osStdout, app.Slug, binding.EnvironmentKey, binding.Access)
			// As `add postgres` does: a read_write app that ran CREATE TABLE
			// at startup got only "permission denied for schema public"
			// (prod hunt r25).
			printAddPostgresMigrationHint(osStdout, database.Name, app.Slug, app.Type, binding.Scope, binding.Access)
		}
	}
	return 0
}

// normalizePostgresAttachArgs permits both of the natural CLI forms:
// `attach DATABASE APP --scope production` and
// `attach --scope production DATABASE APP`.
func normalizePostgresAttachArgs(args []string) []string {
	var flags, positionals []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			flags = append(flags, arg)
			if !strings.Contains(arg, "=") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		positionals = append(positionals, arg)
	}
	return append(flags, positionals...)
}

// stringAlias lets --env and --environment-key share one destination while
// retaining the short flag in the primary user-facing syntax.
type stringAlias struct{ target *string }

func newStringAlias(target *string) *stringAlias { return &stringAlias{target: target} }

func (a *stringAlias) String() string {
	if a == nil || a.target == nil {
		return ""
	}
	return *a.target
}

func (a *stringAlias) Set(value string) error {
	if a == nil || a.target == nil {
		return fmt.Errorf("environment key alias is not initialized")
	}
	*a.target = value
	return nil
}

// cmdPostgresOverage shows or changes the account's compute overage
// (ADR-20261025094915): with it on, databases keep running past the monthly
// allowance until twice it; off, the default, suspends them at the allowance.
// postgresOverageUsage spells the tree's get/set verbs, which dispatch here.
const postgresOverageUsage = "usage: gregale postgres overage get | gregale postgres overage set on|off"

func cmdPostgresOverage(args []string) int {
	fs := newFlagSet("postgres overage", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		PrintUsage(os.Stderr, postgresOverageUsage, "postgres")
		return 1
	}
	choice := ""
	if fs.NArg() != 0 {
		choice = fs.Arg(0)
		if fs.NArg() != 1 || (choice != "on" && choice != "off") {
			PrintUsage(os.Stderr, postgresOverageUsage, "postgres")
			return 1
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var result api.ManagedPostgresOverage
	if choice == "" {
		result, err = client.GetManagedPostgresOverage(context.Background())
	} else {
		result, err = client.SetManagedPostgresOverage(context.Background(), choice == "on")
	}
	if err != nil {
		return printErr("Could not update managed PostgreSQL compute overage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	state := "off: databases are suspended at the monthly allowance"
	if result.Enabled {
		state = "on: databases keep running past the allowance until the ceiling"
	}
	_, _ = fmt.Fprintf(osStdout, "compute overage %s\n", state)
	_, _ = fmt.Fprintf(osStdout, "  compute_allowance:            %s\n", formatComputeUnitHours(result.ComputeAllowanceUnitSeconds))
	_, _ = fmt.Fprintf(osStdout, "  compute_ceiling:              %s\n", formatComputeUnitHours(result.ComputeCeilingUnitSeconds))
	return 0
}

func cmdPostgresUsage(args []string) int {
	fs := newFlagSet("postgres usage", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		PrintUsage(os.Stderr, "usage: gregale postgres usage", "postgres")
		return 1
	}
	if fs.NArg() != 0 {
		// `postgres usage orders` printed only the bare usage line, never
		// that usage is per account (prod hunt r76).
		printCommandValidation(os.Stderr, "postgres usage takes no database: it reports the whole account. For one database run `gregale postgres get %s`.\n", fs.Arg(0))
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	result, err := client.GetManagedPostgresUsage(context.Background())
	if err != nil {
		return printErr("Could not load managed PostgreSQL usage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	_, _ = fmt.Fprintln(osStdout, "managed postgres usage")
	_, _ = fmt.Fprintf(osStdout, "  period_start:                 %s\n", result.PeriodStart.UTC().Format("2006-01-02"))
	_, _ = fmt.Fprintf(osStdout, "  observed_at:                  %s\n", postgresUsageObservedLabel(result.ObservedAt, result.Fresh))
	_, _ = fmt.Fprintf(osStdout, "  policy_enabled:               %t\n", result.PolicyEnabled)
	_, _ = fmt.Fprintf(osStdout, "  fresh:                        %t\n", result.Fresh)
	_, _ = fmt.Fprintf(osStdout, "  guardrail_state:              %s\n", result.GuardrailState)
	_, _ = fmt.Fprintf(osStdout, "  ready_databases:              %d / %d\n", result.ReadyDatabases, result.DatabaseLimit)
	_, _ = fmt.Fprintf(osStdout, "  compute_unit_seconds:         %d (%s)\n", result.ComputeUnitSeconds, formatComputeUnitHours(result.ComputeUnitSeconds))
	if result.ComputeAllowanceUnitSeconds > 0 {
		_, _ = fmt.Fprintf(osStdout, "  compute_allowance:            %s\n", formatComputeUnitHours(result.ComputeAllowanceUnitSeconds))
		if result.ComputeCeilingUnitSeconds > 0 {
			_, _ = fmt.Fprintf(osStdout, "  compute_ceiling:              %s\n", formatComputeUnitHours(result.ComputeCeilingUnitSeconds))
		}
		_, _ = fmt.Fprintf(osStdout, "  compute_cap_state:            %s\n", result.ComputeCapState)
	}
	_, _ = fmt.Fprintf(osStdout, "  storage_byte_seconds:         %d / %d (remaining %d)\n", result.StorageByteSeconds, result.StorageByteSecondsLimit, result.StorageByteSecondsRemaining)
	_, _ = fmt.Fprintf(osStdout, "                                (%s of %s used)\n", formatGiBMonths(result.StorageByteSeconds), formatGiBMonths(result.StorageByteSecondsLimit))
	_, _ = fmt.Fprintf(osStdout, "  history_byte_seconds:         %d (%s)\n", result.HistoryByteSeconds, formatGiBMonths(result.HistoryByteSeconds))
	if result.SnapshotByteSeconds > 0 {
		_, _ = fmt.Fprintf(osStdout, "  snapshot_byte_seconds:        %d (%s)\n", result.SnapshotByteSeconds, formatGiBMonths(result.SnapshotByteSeconds))
	}
	if result.IncludedHistoryBytes > 0 {
		_, _ = fmt.Fprintf(osStdout, "  included_history:             %s per month\n", formatIECBytes(result.IncludedHistoryBytes))
	}
	switch result.HistoryState {
	case "limited":
		_, _ = fmt.Fprintf(osStdout, "  history_state:                limited (24 h restore window until the 1st; run `gregale postgres overage on` to keep the full window)\n")
	case "":
	default:
		_, _ = fmt.Fprintf(osStdout, "  history_state:                %s\n", result.HistoryState)
	}
	_, _ = fmt.Fprintf(osStdout, "  egress_bytes:                 %d (%s)\n", result.EgressBytes, formatIECBytes(result.EgressBytes))
	if result.EgressAllowanceBytes > 0 {
		_, _ = fmt.Fprintf(osStdout, "  egress_allowance:             %.0f GB per database\n", float64(result.EgressAllowanceBytes)/1e9)
		_, _ = fmt.Fprintf(osStdout, "  egress_state:                 %s\n", result.EgressState)
	}
	if note := postgresHoldNote(result.Hold); note != "" {
		_, _ = fmt.Fprintf(osStdout, "  hold:                         %s (every database is %s)\n", result.Hold, note)
	}
	_, _ = fmt.Fprint(osStdout, renderPostgresDatabaseUsage(result.Databases))
	return 0
}

// renderPostgresDatabaseUsage is the month's compute by database
// (ADR-20261125231222); a deleted database keeps its compute.
func renderPostgresDatabaseUsage(databases []api.ManagedPostgresDatabaseUsage) string {
	if len(databases) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nby database (this month)\n")
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "  DATABASE\tCOMPUTE\tSTARTS\tAWAKE")
	for _, d := range databases {
		name := d.Name
		if name == "" {
			name = "(deleted) " + d.DatabaseID
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s\t%d\t%s\n", name, formatComputeUnitHours(d.ComputeUnitSeconds), d.Starts, formatAwake(d.AwakeSeconds))
	}
	_ = tw.Flush()
	b.WriteString("Run `gregale postgres activity DATABASE` to see what kept one awake.\n")
	return b.String()
}

// postgresBillingMonthSeconds matches the 31-day month apid uses to turn the
// plan storage entitlement into a byte-second ceiling, so that ceiling reads
// as a whole number of GiB-months.
const postgresBillingMonthSeconds = 31 * 24 * 60 * 60

// formatGiBMonths renders a byte-second meter readably; raw byte-seconds
// on the canary ran to nineteen digits. Small readings step down to
// GiB-hours or MiB-hours so a fresh database does not print 0.00.
func formatGiBMonths(byteSeconds int64) string {
	gibSeconds := float64(byteSeconds) / float64(int64(1)<<30)
	switch {
	case byteSeconds == 0 || gibSeconds/postgresBillingMonthSeconds >= 0.01:
		return fmt.Sprintf("%.2f GiB-months", gibSeconds/postgresBillingMonthSeconds)
	case gibSeconds/3600 >= 0.01:
		return fmt.Sprintf("%.2f GiB-hours", gibSeconds/3600)
	default:
		return fmt.Sprintf("%.2f MiB-hours", gibSeconds*1024/3600)
	}
}

func formatComputeUnitHours(seconds int64) string {
	return fmt.Sprintf("%.2f CU-hours", float64(seconds)/3600)
}

func formatIECBytes(value int64) string {
	units := []string{"KiB", "MiB", "GiB", "TiB"}
	if value < 1024 {
		return fmt.Sprintf("%d B", value)
	}
	size, unit := float64(value)/1024, 0
	for size >= 1024 && unit < len(units)-1 {
		size, unit = size/1024, unit+1
	}
	return fmt.Sprintf("%.1f %s", size, units[unit])
}

// postgresUsageObservedLabel explains a missing observation on a fresh
// summary: fresh means no observation is overdue, which also holds before the
// first one, and "never" next to "fresh: true" read as a contradiction
// (Snapbox SB-12).
func postgresUsageObservedLabel(observedAt *time.Time, fresh bool) string {
	label := formatPostgresObservedAt(observedAt)
	if label == "never" && fresh {
		return "never (no usage metered yet; nothing is overdue)"
	}
	return label
}

func formatPostgresObservedAt(observedAt *time.Time) string {
	if observedAt == nil || observedAt.IsZero() {
		return "never"
	}
	return observedAt.UTC().Format(time.RFC3339)
}

func cmdPostgresList(args []string) int {
	fs := newFlagSet("postgres list", flag.ContinueOnError)
	selector := addSelectorFlag(fs)
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale postgres list [-l SELECTOR]", "postgres")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var resp api.ManagedPostgresDatabaseList
	if *selector != "" {
		resp, err = selectedDatabases(context.Background(), client, *selector)
	} else {
		resp, err = client.ListManagedPostgresDatabases(context.Background())
	}
	if err != nil {
		return printErr("Could not list managed PostgreSQL databases", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	if len(resp.Items) == 0 && *selector != "" {
		_, _ = fmt.Fprintf(osStdout, "No database matches %s\n", *selector)
		return 0
	}
	if len(resp.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No managed PostgreSQL databases.")
		return 0
	}
	// A tabwriter keeps names longer than 20 characters
	// (python-getting-started-db) from shifting their row (prod hunt r52).
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tNAME\tREGION\tCLASS\tSTATE\tSTORAGE")
	for _, database := range resp.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", database.ID, database.Name, database.Region, database.ServiceClass, postgresDisplayState(database), formatPostgresStorage(database.StorageLimitBytes))
	}
	_ = tw.Flush()
	for _, database := range resp.Items {
		if database.RestorableUntil != "" {
			_, _ = fmt.Fprintf(osStdout, "%s is scheduled for deletion; undo before %s with: gregale postgres recover %s\n", database.Name, database.RestorableUntil, database.Name)
		} else if database.RestoreSlotUntil != "" {
			_, _ = fmt.Fprintf(osStdout, "%s is a restored copy past your plan's database limit; its delete is scheduled at %s unless you delete its source, purge another database or upgrade first\n", database.Name, database.RestoreSlotUntil)
		} else if note := postgresKeptForCopiesNote(database, resp.Items); note != "" {
			_, _ = fmt.Fprintf(osStdout, "%s is %s\n", database.Name, note)
		} else if note := postgresPlanExcessNote(database); note != "" {
			_, _ = fmt.Fprintf(osStdout, "%s is %s\n", database.Name, note)
		} else if note := postgresHoldNote(database.Hold); note != "" {
			_, _ = fmt.Fprintf(osStdout, "%s is %s\n", database.Name, note)
		}
	}
	return 0
}

func cmdPostgresCreate(args []string) int {
	args = normalizePostgresArgs(args)
	fs := newFlagSet("postgres create", flag.ContinueOnError)
	region := fs.String("region", "", "region (default: the platform default)")
	major := fs.Int("postgres-major", api.ManagedPostgresDefaultMajor, "PostgreSQL major version")
	serviceClass := fs.String("class", "development", "service class: development|burstable|production")
	availability := fs.String("availability", "single_zone", "availability: single_zone|high_availability")
	scaleToZero := fs.Bool("scale-to-zero", true, "suspend compute when idle")
	storage := fs.Int64("storage-bytes", 0, "storage limit in bytes (0 uses plan allowance)")
	restoreWindow := fs.Int64("restore-window-seconds", 0, "point-in-time restore window (0 uses plan allowance)")
	// `postgres create --help` shows the flags first; the name may come on
	// either side of them (Hunt 33 H33-24).
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if invalidPostgresChoice("postgres create", "class", *serviceClass, "availability", *availability) {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, "usage: gregale postgres create NAME [--region REGION] [--postgres-major N] [--class development|burstable|production] [--availability single_zone|high_availability] [--scale-to-zero[=BOOL]] [--storage-bytes N] [--restore-window-seconds N]", "postgres")
		return 1
	}
	if *storage < 0 || *restoreWindow < 0 || !postgresServiceClassOK(*serviceClass) || !postgresAvailabilityOK(*availability) {
		PrintUsage(os.Stderr, "usage: gregale postgres create NAME [--region REGION] [--postgres-major N] [--class development|burstable|production] [--availability single_zone|high_availability] [--scale-to-zero[=BOOL]] [--storage-bytes N] [--restore-window-seconds N]", "postgres")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	result, err := client.CreateManagedPostgresDatabase(ctx, api.CreateManagedPostgresDatabaseRequest{
		Name: fs.Arg(0), Region: defaultPostgresRegion(ctx, client, *region), PostgresMajor: *major, ServiceClass: *serviceClass,
		Availability: *availability, ScaleToZero: scaleToZero, StorageLimitBytes: *storage,
		RestoreWindowSeconds: *restoreWindow,
	})
	if err != nil {
		return printErr("Could not create managed PostgreSQL database", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	renderPostgresDatabase(osStdout, result)
	return 0
}

func cmdPostgresGet(args []string) int {
	id, ok := onePostgresID("postgres get", args)
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	org := client.ProjectOrganization()
	id, err = postgresDatabaseIDInOrganization(ctx, client, org, id)
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	result, err := getPostgresDatabaseInOrganization(ctx, client, org, id)
	if err != nil {
		return printErr("Could not load managed PostgreSQL database", err)
	}
	readiness := result.RestoreEvidence()
	result.RestoreReadiness = &readiness
	verification := result.RestoreVerificationEvidence()
	result.LatestRestoreVerification = &verification
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	renderPostgresDatabase(osStdout, result)
	return 0
}

// cmdPostgresDelete schedules the delete (ADR-20261029174950): the database
// stops at once and can be undeleted until its restorable_until. --purge
// deletes it and its restore history at once. Either way the interactive path
// asks for the database's name, the way `app delete` asks for the slug.
func cmdPostgresDelete(args []string) int {
	flags, positional := splitArgsForFlags(args, "quiet", "yes", "purge")
	fs := newFlagSet("postgres delete", flag.ContinueOnError)
	quiet := fs.Bool("quiet", false, "skip the typed confirmation (for scripts)")
	fs.BoolVar(quiet, "yes", false, "confirm deletion without prompting")
	purge := fs.Bool("purge", false, "delete at once, without the undo window; this cannot be undone")
	if err := fs.Parse(append(flags, positional...)); err != nil {
		return 1
	}
	if fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres delete <database> [--purge] [--yes|--quiet]", "postgres")
		return 1
	}
	if code := requireAutomationConfirmation(*quiet, "--yes (or --quiet)"); code != 0 {
		return code
	}
	if !*quiet && jsonOutput {
		return printErr("Confirmation required", errors.New("postgres delete requires --yes or --quiet in JSON mode"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	id, err := postgresDatabaseID(context.Background(), client, fs.Arg(0))
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	if !*quiet {
		database, err := client.GetManagedPostgresDatabase(context.Background(), id)
		if err != nil {
			return printErr("Could not load managed PostgreSQL database", err)
		}
		_, _ = fmt.Fprintln(osStderr, postgresDeletePrompt(database, *purge))
		if !requireTyped(database.Name) {
			return 130
		}
	}
	deleteDatabase := client.DeleteManagedPostgresDatabase
	if *purge {
		deleteDatabase = client.PurgeManagedPostgresDatabase
	}
	result, err := deleteDatabase(context.Background(), id)
	if err != nil {
		return printErr("Could not delete managed PostgreSQL database", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	printPostgresDeleted(osStdout, result)
	return 0
}

// postgresDeletePrompt says what the delete will do. Only a ready database
// gets the undo window; the API deletes any other at once.
func postgresDeletePrompt(database api.ManagedPostgresDatabase, purge bool) string {
	if purge || database.State != "ready" {
		return fmt.Sprintf("Delete managed PostgreSQL database %q (%s) now? Its data and point-in-time restore history are deleted at the provider and cannot be recovered.", database.Name, database.ID)
	}
	days := int(api.ManagedPostgresDeleteGracePeriod / (24 * time.Hour))
	return fmt.Sprintf("Delete managed PostgreSQL database %q (%s)? It stops at once. For %d days `gregale postgres recover %s` brings it back with its data; after that it is deleted for good.", database.Name, database.ID, days, database.Name)
}

func printPostgresDeleted(w io.Writer, database api.ManagedPostgresDatabase) {
	if database.RestorableUntil == "" {
		_, _ = fmt.Fprintf(w, "Managed PostgreSQL database %s is %s.\n", database.ID, database.State)
		return
	}
	name := database.Name
	if name == "" {
		name = database.ID
	}
	_, _ = fmt.Fprintf(w, "Managed PostgreSQL database %s (%s) is scheduled for deletion.\n", name, database.ID)
	_, _ = fmt.Fprintf(w, "Undo before %s with: gregale postgres recover %s\n", database.RestorableUntil, name)
	_, _ = fmt.Fprintf(w, "Until then it counts toward your plan's database limit. To delete it now: gregale postgres delete %s --purge\n", name)
}

// cmdPostgresUndelete returns a database whose delete is scheduled to ready
// while its restorable_until is in the future (ADR-20261029174950).
func cmdPostgresUndelete(args []string) int {
	reference, ok := onePostgresID("postgres recover", args)
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	id, err := postgresDatabaseID(context.Background(), client, reference)
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	result, err := client.UndeleteManagedPostgresDatabase(context.Background(), id)
	if err != nil {
		return printErr("Could not undelete managed PostgreSQL database", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	renderPostgresDatabase(osStdout, result)
	return 0
}

func cmdPostgresRestore(args []string) int {
	args = normalizePostgresArgs(args)
	fs := newFlagSet("postgres restore", flag.ContinueOnError)
	check := fs.Bool("check", false, "inspect archived recovery evidence for the timestamp")
	name := fs.String("name", "", "name for the restored database")
	pointInTime := fs.String("point-in-time", "", "RFC3339 restore timestamp")
	region := fs.String("region", "", "restore in the database's configured recovery region")
	latest := fs.Bool("latest", false, "restore the latest verified point in the recovery region")
	switchApp := fs.String("switch", "", "move this app to the restored copy, keeping its code")
	dryRun := fs.Bool("dry-run", false, "with --switch: preview the database switch without starting it")
	planHash := fs.String("plan-hash", "", "with --switch: apply the reviewed preview")
	planFile := fs.String("plan", "", "apply a saved rehearsal restore-switch preview")
	rehearsalRun := fs.String("rehearsal-run", "", "with --switch: use this app rehearsal in the review")
	scope := fs.String("env", "", "with --switch: the environment whose bindings move (default default)")
	confirmed := fs.Bool("yes", false, "approve the saved plan or switch without prompting")
	noWait := fs.Bool("no-wait", false, "return once the switch starts")
	timeout := fs.Duration("timeout", databaseSwitchDefaultTimeout, "wait deadline for a switch")
	interval := fs.Duration("poll-interval", 2*time.Second, "poll interval for a switch")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	const ordinaryUsage = "usage: gregale postgres restore DATABASE --name NAME --point-in-time RFC3339 [--switch APP [--env SCOPE] [--rehearsal-run UUID] [--dry-run | [--yes] [--no-wait] [--plan-hash HASH]]]"
	const previewUsage = "usage: gregale postgres restore DATABASE (--point-in-time RFC3339 | --region REGION --latest) (--check | --name NAME [--switch APP [--env SCOPE] [--yes] [--no-wait]])"
	if flagSet(fs, "plan") {
		valid := fs.NArg() == 0 && *planFile != "" && *confirmed && *timeout > 0 && *interval > 0
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "plan", "yes", "no-wait", "timeout", "poll-interval":
			default:
				valid = false
			}
		})
		if !valid {
			return printErr("Invalid restore switch approval", api.ErrValidation("use gregale postgres restore --plan FILE --yes with optional wait settings"))
		}
		return cmdPostgresApplyRestoreSwitchPlan(*planFile, postgresRestoreSwitch{noWait: *noWait, timeout: *timeout, interval: *interval})
	}
	if *check {
		valid := fs.NArg() == 1 && *pointInTime != ""
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "check" && f.Name != "point-in-time" {
				valid = false
			}
		})
		if !valid {
			PrintUsage(os.Stderr, previewUsage, "postgres")
			return 1
		}
		return cmdPostgresRestoreCheck(fs.Arg(0), *pointInTime)
	}
	if fs.NArg() != 1 || *name == "" || (*pointInTime != "") == *latest || *latest && *region == "" ||
		*region != "" && *switchApp != "" || *timeout <= 0 || *interval <= 0 ||
		*switchApp == "" && (*scope != "" || *confirmed || *noWait || *dryRun || *planHash != "" || *rehearsalRun != "") ||
		*rehearsalRun != "" && (!api.ValidPostgresAppRehearsalID(*rehearsalRun) || !*dryRun && *planHash == "") ||
		*dryRun && (*confirmed || *noWait || *planHash != "") {
		usage := ordinaryUsage
		if *region != "" || *latest {
			usage = previewUsage
		}
		PrintUsage(os.Stderr, usage, "postgres")
		return 1
	}
	if *switchApp != "" {
		return cmdPostgresRestoreSwitch(postgresRestoreSwitch{database: fs.Arg(0), name: *name, pointInTime: *pointInTime, app: *switchApp,
			scope: *scope, confirmed: *confirmed, noWait: *noWait, dryRun: *dryRun, planHash: *planHash, rehearsalRun: *rehearsalRun, timeout: *timeout, interval: *interval})
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var sourceID string
	if *region == "" {
		sourceID, err = postgresDatabaseID(ctx, client, fs.Arg(0))
	} else {
		sourceID, err = postgresConditions.resolveRef(ctx, client, fs.Arg(0))
	}
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	request := api.RestoreManagedPostgresDatabaseRequest{Name: *name, PointInTime: *pointInTime, Region: *region}
	var result api.ManagedPostgresDatabase
	if org := client.ProjectOrganization(); *region != "" && org != "" {
		result, err = client.RestoreOrgManagedPostgresDatabase(ctx, org, sourceID, request)
	} else {
		result, err = client.RestoreManagedPostgresDatabase(ctx, sourceID, request)
	}
	if err != nil {
		return printErr("Could not restore managed PostgreSQL database", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	renderPostgresDatabase(osStdout, result)
	return 0
}

func cmdPostgresBindings(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale postgres bindings <list|create|get|rotate|delete> ...", "postgres")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdPostgresBindingsList(args[1:])
	case subCreate:
		return cmdPostgresBindingsCreate(args[1:])
	case subGet:
		return cmdPostgresBindingsGet(args[1:])
	case "rotate":
		return cmdPostgresBindingsRotate(args[1:])
	case "timeouts":
		return cmdPostgresBindingTimeouts(args[1:])
	case "delete":
		return cmdPostgresBindingsDelete(args[1:])
	default:
		printCommandValidation(os.Stderr, "unknown postgres bindings subcommand %q\n", args[0])
		return unknownSubcommandChoices(os.Stderr, "postgres bindings", nestedCliCommand("postgres", "bindings"), args[0])
	}
}

func cmdPostgresBindingsList(args []string) int {
	databaseID, ok := onePostgresID("postgres bindings list", args)
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	databaseID, err = postgresDatabaseID(context.Background(), client, databaseID)
	if err != nil {
		return printErr("Could not find managed PostgreSQL database", err)
	}
	resp, err := client.ListManagedPostgresBindings(context.Background(), databaseID)
	if err != nil {
		return printErr("Could not list PostgreSQL bindings", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	if len(resp.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No bindings for this database.")
		return 0
	}
	for _, binding := range resp.Items {
		renderPostgresBinding(osStdout, binding)
	}
	return 0
}

func cmdPostgresBindingsCreate(args []string) int {
	args = normalizePostgresArgs(args)
	fs := newFlagSet("postgres bindings create", flag.ContinueOnError)
	app := fs.String("app", "", "app ID (required)")
	scope := fs.String("scope", "", "environment scope (required)")
	environmentKey := fs.String("environment-key", "", "environment variable name (required)")
	access := fs.String("access", "read_write", "backend-supported credential access: read_write|read_only|migration|data_api|session|auth")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if invalidPostgresChoice("postgres bindings create", "access", *access) {
		return 1
	}
	if fs.NArg() != 1 || *app == "" || *scope == "" || *environmentKey == "" || !postgresAccessOK(*access) {
		PrintUsage(os.Stderr, "usage: gregale postgres bindings create DATABASE_ID --app APP_ID --env SCOPE --environment-key KEY [--access read_write|read_only|migration|data_api|session|auth]", "postgres")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	result, err := client.CreateManagedPostgresBinding(context.Background(), fs.Arg(0), api.CreateManagedPostgresBindingRequest{AppID: *app, Scope: *scope, EnvironmentKey: *environmentKey, Access: *access})
	if err != nil {
		return printErr("Could not create PostgreSQL binding", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	renderPostgresBinding(osStdout, result)
	return 0
}

func cmdPostgresBindingsGet(args []string) int {
	id, ok := onePostgresID("postgres bindings get", args)
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	result, err := client.GetManagedPostgresBinding(context.Background(), id)
	if err != nil {
		return printErr("Could not load PostgreSQL binding", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	renderPostgresBinding(osStdout, result)
	return 0
}

func cmdPostgresBindingsRotate(args []string) int {
	usage := "usage: gregale postgres bindings rotate ID [--wait] [--wait-timeout DURATION] [--poll-interval DURATION]"
	positionals, waitOptions, ok := parseBindingRotationWaitArgs(args, "postgres bindings rotate", 1, postgresBindingRotationWaitTimeoutDefault)
	if !ok {
		PrintUsage(osStderr, usage, "postgres")
		return 1
	}
	id := strings.TrimSpace(positionals[0])
	if id == "" {
		PrintUsage(osStderr, usage, "postgres")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	before, beforeErr := client.GetManagedPostgresBinding(context.Background(), id)
	result, err := client.RotateManagedPostgresBinding(context.Background(), id)
	if err != nil {
		adopted, ok := adoptRotationAfterUncertainError(context.Background(), client, err, id, before, beforeErr)
		if !ok {
			return printErr("Could not rotate PostgreSQL binding", err)
		}
		result = adopted
	} else if beforeErr == nil && before.RotationPending && result.CredentialGeneration == before.CredentialGeneration {
		PrintWarn(osStderr, "A rotation was already in progress (generation %d); this call joined it instead of starting another.", result.CredentialGeneration)
	}
	timedOut := false
	if waitOptions.Wait {
		result, timedOut, err = waitForBindingRotation(context.Background(), result, waitOptions,
			func(binding api.ManagedPostgresBinding) bool { return binding.RotationPending },
			func(ctx context.Context) (api.ManagedPostgresBinding, error) {
				return client.GetManagedPostgresBinding(ctx, id)
			},
		)
		if err != nil {
			return printErr("Could not check PostgreSQL binding rotation", err)
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		renderPostgresBinding(osStdout, result)
	}
	if timedOut {
		PrintFail(osStderr, "timed out after %s waiting for PostgreSQL binding %s rotation; the rotation continues: check it with gregale postgres bindings get %s", waitOptions.WaitTimeout, id, id)
		return 1
	}
	return 0
}

func cmdPostgresBindingsDelete(args []string) int {
	// Every other delete takes --yes; this one has no prompt, so it is
	// accepted and changes nothing (Hunt 33 H33-61).
	args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return arg == "--yes" || arg == "-yes" || arg == "--yes=true" })
	id, ok := onePostgresID("postgres bindings delete", args)
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	result, err := client.DeleteManagedPostgresBinding(context.Background(), id)
	if err != nil {
		return printErr("Could not delete PostgreSQL binding", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL binding %s is %s.\n", result.ID, result.State)
	return 0
}

func onePostgresID(command string, args []string) (string, bool) {
	args = normalizePostgresArgs(args)
	fs := newFlagSet(command, flag.ContinueOnError)
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "" {
		PrintUsage(os.Stderr, "usage: gregale "+strings.ReplaceAll(command, " ", " ")+" ID", "postgres")
		return "", false
	}
	return fs.Arg(0), true
}

// normalizePostgresArgs lets customers put the required resource name/ID
// before flags (the conventional `gregale postgres create NAME --region eu`)
// while still using the standard Go flag parser underneath.
func normalizePostgresArgs(args []string) []string {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return args
	}
	return append(append([]string(nil), args[1:]...), args[0])
}

// postgresFlagVocab is the closed vocabulary of each enumerated postgres flag.
var postgresFlagVocab = map[string][]string{
	"class":        {"development", "burstable", "production"},
	"availability": {"single_zone", "high_availability"},
	"access":       {"read_write", "read_only", "migration", "data_api", "session"},
}

// postgresVocab is a flag's vocabulary. The access mode of application Auth,
// a dark launch (unreleased.go), joins it only while Auth is turned on, as
// the run's or cached view shows; postgresAccessOK asks the account when the
// mode is actually requested.
func postgresVocab(name string) []string {
	if name == "access" && applicationAuthOffline() {
		return append(slices.Clone(postgresFlagVocab[name]), "auth")
	}
	return postgresFlagVocab[name]
}

func postgresServiceClassOK(value string) bool {
	return slices.Contains(postgresVocab("class"), value)
}

func postgresAvailabilityOK(value string) bool {
	return slices.Contains(postgresVocab("availability"), value)
}

func postgresAccessOK(value string) bool {
	// The API checks the account flag and target provider for this mode.
	// Keep it out of shared hints, where the target provider is unknown.
	if value == "auth" {
		return applicationAuthForAccount()
	}
	return value == "replica_only" || slices.Contains(postgresVocab("access"), value)
}

// invalidPostgresChoice names the first enumerated flag whose value is outside
// its vocabulary and reports whether it found one. Pairs are flag name then
// value. A bare usage line left `--class prod` looking like a syntax error.
func invalidPostgresChoice(command string, flagValues ...string) bool {
	for i := 0; i+1 < len(flagValues); i += 2 {
		name, value := flagValues[i], flagValues[i+1]
		if name == "access" && postgresAccessOK(value) {
			continue
		}
		if vocab := postgresVocab(name); !slices.Contains(vocab, value) {
			printCommandValidation(os.Stderr, "gregale %s: invalid --%s %q (want %s)\n", command, name, value, strings.Join(vocab, "|"))
			return true
		}
	}
	return false
}

func formatPostgresStorage(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	const gib = int64(1 << 30)
	if bytes%gib == 0 {
		return strconv.FormatInt(bytes/gib, 10) + " GiB"
	}
	return strconv.FormatInt(bytes, 10) + " B"
}

func renderPostgresDatabase(w io.Writer, database api.ManagedPostgresDatabase) {
	_, _ = fmt.Fprintf(w, "postgres database %s\n", database.ID)
	_, _ = fmt.Fprintf(w, "  name:             %s\n", database.Name)
	_, _ = fmt.Fprintf(w, "  region:           %s\n", database.Region)
	_, _ = fmt.Fprintf(w, "  postgres_major:   %d\n", database.PostgresMajor)
	_, _ = fmt.Fprintf(w, "  class:            %s\n", database.ServiceClass)
	_, _ = fmt.Fprintf(w, "  availability:     %s\n", database.Availability)
	_, _ = fmt.Fprintf(w, "  scale_to_zero:    %t\n", database.ScaleToZero)
	if database.ScaleToZero && database.SuspendTimeoutSeconds > 0 {
		source := "default"
		if database.SuspendTimeoutCustom {
			source = "set with suspend-timeout"
		}
		_, _ = fmt.Fprintf(w, "  suspend_timeout:  %s (%s)\n", time.Duration(database.SuspendTimeoutSeconds)*time.Second, source)
		_, _ = fmt.Fprintf(w, "  wake_with_app:    %t\n", database.WakeWithApp)
	}
	_, _ = fmt.Fprintf(w, "  storage_limit:    %s\n", formatPostgresStorage(database.StorageLimitBytes))
	if database.RestoreReadiness == nil {
		_, _ = fmt.Fprintf(w, "  restore_window:   %s\n", formatPostgresDuration(database.RestoreWindowSeconds))
	}
	_, _ = fmt.Fprintf(w, "  state:            %s\n", postgresDisplayState(database))
	if database.RestorableUntil != "" {
		_, _ = fmt.Fprintf(w, "  restorable_until: %s (gregale postgres recover %s)\n", database.RestorableUntil, database.Name)
	}
	if database.RestoreReadiness != nil {
		renderPostgresRestoreReadiness(w, *database.RestoreReadiness)
	}
	if database.RestoreRange != nil && (database.RestoreReadiness == nil || database.RestoreReadiness.Status == "unknown") {
		_, _ = fmt.Fprintf(w, "  restore_range:    %s to %s (configured bounds)\n", database.RestoreRange.Earliest, database.RestoreRange.Latest)
	}
	if database.LatestRestoreVerification != nil {
		renderPostgresRestoreVerification(w, *database.LatestRestoreVerification)
	}
	renderPostgresRestoreDrillSummary(w, database.LatestRestoreDrillAttempt, database.LatestRestoreDrill)
	if database.RestoreSlotUntil != "" {
		_, _ = fmt.Fprintf(w, "  restore_slot_until: %s (a temporary copy past your plan's database limit; delete its source, purge another database or upgrade to keep it)\n", database.RestoreSlotUntil)
	}
	if database.MaskedBranch {
		_, _ = fmt.Fprintf(w, "  masked_from:      %s\n", database.RestoreSourceDatabaseID)
	} else if database.RestoreSourceDatabaseID != "" {
		_, _ = fmt.Fprintf(w, "  restored_from:    %s at %s\n", database.RestoreSourceDatabaseID, database.RestorePointInTime)
	}
	if database.ExpiresAt != "" {
		_, _ = fmt.Fprintf(w, "  expires_at:       %s (bindings revoked and purged then)\n", database.ExpiresAt)
	}
	if note := postgresPlanExcessNote(database); note != "" {
		_, _ = fmt.Fprintf(w, "  plan_excess:      %s (%s)\n", database.PlanExcess, note)
	}
	if note := postgresHoldNote(database.Hold); note != "" {
		_, _ = fmt.Fprintf(w, "  hold:             %s (%s)\n", database.Hold, note)
	}
	if health := database.Health; health != nil {
		_, _ = fmt.Fprintf(w, "  provider_health:  %s (fresh=%t)\n", health.Status, health.Fresh)
		_, _ = fmt.Fprintf(w, "  compute_state:    %s\n", health.ComputeState)
		if health.CheckedAt != "" {
			_, _ = fmt.Fprintf(w, "  health_checked:   %s\n", health.CheckedAt)
		}
		if health.LastSuccessAt != "" {
			_, _ = fmt.Fprintf(w, "  health_success:   %s\n", health.LastSuccessAt)
		}
		if health.LastErrorCode != "" {
			_, _ = fmt.Fprintf(w, "  health_error:     %s\n", health.LastErrorCode)
		}
	}
	if database.LastErrorCode != "" {
		_, _ = fmt.Fprintf(w, "  last_error_code:  %s\n", database.LastErrorCode)
	}
	if note := postgresKeptForCopiesNote(database, nil); note != "" {
		_, _ = fmt.Fprintf(w, "  note:             %s\n", note)
	}
	_, _ = fmt.Fprintf(w, "  created_at:       %s\n", database.CreatedAt)
	_, _ = fmt.Fprintf(w, "  updated_at:       %s\n", database.UpdatedAt)
}

func renderPostgresRestoreReadiness(w io.Writer, readiness api.ManagedPostgresRestoreReadiness) {
	_, _ = fmt.Fprintf(w, "  Restore readiness: %s (%s)\n", readiness.Status, readiness.Code)
	_, _ = fmt.Fprintf(w, "    %s\n", readiness.Detail)
	_, _ = fmt.Fprintf(w, "    Configured window: %s\n", formatPostgresDuration(readiness.ConfiguredWindowSeconds))
	if readiness.EffectiveWindowSeconds != nil {
		label := "Effective window"
		if readiness.Status == "unknown" {
			label = "Provider retention policy"
		}
		_, _ = fmt.Fprintf(w, "    %s: %s\n", label, formatPostgresDuration(*readiness.EffectiveWindowSeconds))
	}
	if readiness.Range != nil {
		_, _ = fmt.Fprintf(w, "    Restore bounds: %s to %s\n", readiness.Range.Earliest, readiness.Range.Latest)
	}
}

func renderPostgresRestoreVerification(w io.Writer, verification api.ManagedPostgresRestoreVerification) {
	_, _ = fmt.Fprintf(w, "  Latest restore lineage: %s (%s)\n", verification.Status, verification.Code)
	_, _ = fmt.Fprintf(w, "    %s\n", verification.Detail)
	if verification.Status == "verified" {
		_, _ = fmt.Fprintf(w, "    Restored copy: %s (%s)\n", verification.TargetDatabaseID, verification.TargetState)
		_, _ = fmt.Fprintf(w, "    Restore point: %s\n", verification.PointInTime)
		_, _ = fmt.Fprintf(w, "    Verified at: %s\n", verification.VerifiedAt)
	}
}

func renderPostgresBinding(w io.Writer, binding api.ManagedPostgresBinding) {
	_, _ = fmt.Fprintf(w, "binding %s\n", binding.ID)
	_, _ = fmt.Fprintf(w, "  database_id:      %s\n", binding.DatabaseID)
	_, _ = fmt.Fprintf(w, "  app_id:            %s\n", binding.AppID)
	_, _ = fmt.Fprintf(w, "  scope:             %s\n", binding.Scope)
	_, _ = fmt.Fprintf(w, "  environment_key:   %s\n", binding.EnvironmentKey)
	_, _ = fmt.Fprintf(w, "  access:            %s\n", binding.Access)
	_, _ = fmt.Fprintf(w, "  credential_generation: %d\n", binding.CredentialGeneration)
	_, _ = fmt.Fprintf(w, "  rotation_pending:  %t\n", binding.RotationPending)
	_, _ = fmt.Fprintf(w, "  state:             %s\n", binding.State)
	if binding.LastErrorCode != "" {
		_, _ = fmt.Fprintf(w, "  last_error_code:   %s\n", binding.LastErrorCode)
	}
}

func formatPostgresDuration(seconds int64) string {
	if seconds <= 0 {
		return "0s"
	}
	const day = int64(24 * 60 * 60)
	if seconds%day == 0 {
		return strconv.FormatInt(seconds/day, 10) + "d"
	}
	return strconv.FormatInt(seconds, 10) + "s"
}

// adoptRotationAfterUncertainError recovers a rotation whose response was
// lost. On production-us `bindings rotate --wait` failed with "Could not reach
// Gregale" after 26.6 s while the rotation had committed and the running app
// had already switched to the new role (live test 2026-10-14). Only a
// server-side or transport failure is uncertain; a generation past the one
// read before the call is this rotation.
func adoptRotationAfterUncertainError(ctx context.Context, client interface {
	GetManagedPostgresBinding(context.Context, string) (api.ManagedPostgresBinding, error)
}, err error, id string, before api.ManagedPostgresBinding, beforeErr error) (api.ManagedPostgresBinding, bool) {
	var apiErr *APIError
	if beforeErr != nil || errors.As(err, &apiErr) && apiErr.Problem.Status < 500 {
		return api.ManagedPostgresBinding{}, false
	}
	now, getErr := client.GetManagedPostgresBinding(ctx, id)
	if getErr != nil || now.CredentialGeneration <= before.CredentialGeneration {
		return api.ManagedPostgresBinding{}, false
	}
	return now, true
}

// postgresPlanExcessNote explains a database the plan no longer includes
// (ADR-20261102125208); empty for any other database.
func postgresPlanExcessNote(database api.ManagedPostgresDatabase) string {
	switch database.PlanExcess {
	case "database_limit":
		return "suspended: your plan allows fewer databases than you have; its data is kept. Upgrade or delete a database to resume it"
	case "service_class":
		return fmt.Sprintf("suspended: your plan does not include the %s class; its data is kept. Upgrade, or resize it to a class your plan includes with gregale postgres resize, to resume it", database.ServiceClass)
	default:
		return ""
	}
}

// postgresHoldNote explains why the platform holds a ready database
// (ADR-20261110160000 amendment 2026-11-10); empty when nothing does, and for
// plan_excess, which postgresPlanExcessNote explains.
func postgresHoldNote(hold string) string {
	switch hold {
	case api.ManagedPostgresHoldComputeCeiling:
		return "held: the account used this month's database compute; it refuses connections until the 1st of next month or an upgrade. Its data is kept"
	case api.ManagedPostgresHoldEgress:
		return "held: it sent its own monthly egress allowance; it refuses connections until the 1st of next month. Its data is kept"
	case api.ManagedPostgresHoldInactive:
		return "held: the account is suspended; it refuses connections until the account is active again. Its data is kept"
	case api.ManagedPostgresHoldPreview:
		return "held: PR preview databases pause once the account used 80% of this month's database compute. Its data is kept"
	default:
		return ""
	}
}

// postgresKeptForCopiesNote explains a deleted database that waits for its
// restore copies (ADR-20261103091657). `postgres list` showed it as
// `deleting` with no note and `postgres get` printed only
// restore_copies_remain (prod hunt r69). all, when given, names the copies.
func postgresKeptForCopiesNote(database api.ManagedPostgresDatabase, all []api.ManagedPostgresDatabase) string {
	if database.State != "deleting" || database.LastErrorCode != "restore_copies_remain" {
		return ""
	}
	var copies []string
	for _, other := range all {
		if other.RestoreSourceDatabaseID == database.ID && other.State != "deleting" && other.State != "deleted" {
			copies = append(copies, other.Name)
		}
	}
	which := "its restore copies (databases whose restored_from is " + database.ID + ")"
	if len(copies) > 0 {
		which = "its restore copies: " + strings.Join(copies, ", ")
	}
	return "deleted and kept for " + which + "; it is purged once they are deleted and no longer counts toward your database limit"
}
