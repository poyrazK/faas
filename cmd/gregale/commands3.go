// commands3.go — `gregale secrets` subcommand (spec §11/G2).
//
// `gregale secrets {list,set,unset} --app <slug>` is the customer surface for
// sealed-at-rest env injection. The CLI transports plaintext values only
// over TLS to apid; the seal happens server-side and the ciphertext never
// re-enters the CLI.
//
// Operations:
//   gregale secrets list   --app <slug> [--scope <name>] [--class persistent|ephemeral]
//   gregale secrets set    --app <slug> KEY=VALUE [--from-stdin] [--scope <name>] [--class persistent|ephemeral]
//   gregale secrets unset  --app <slug> KEY [--scope <name>] [--wait-for-ack [--timeout 2m]]
//
// `--from-stdin` reads the value from stdin (one pair per line, KEY=VALUE)
// for pipelines that need to avoid putting the plaintext in shell
// history. Most usage is the inline form.
//
// `--scope` (ADR-092 PR-B) selects which env-scope the call targets; when it
// is omitted, a linked project environment is used when available;
// the reserved sentinel `__all__` is rejected server-side as
// env_scope_reserved on PUT/DELETE/POST (single-row writes) but is
// accepted on GET (where it returns the nested `secrets_by_scope`
// map). Omitted scope defaults to `default` server-side, so
// pre-PR-B callers see no behaviour change.

package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
)

// osStdout and osStdin are the package-level I/O seams so tests can pipe
// data in (--from-stdin) and capture output (success messages) without
// spawning a subprocess. Production wiring points them at the real
// os.Stdout / os.Stdin.
var (
	osStdout io.Writer = os.Stdout
	osStdin  io.Reader = os.Stdin
	// osStderr is the same seam for stderr, used by the issue #744 /
	// ADR-086 NestedMarkerHintError path so tests can capture the hint
	// line without a subprocess. Production wiring points at os.Stderr.
	osStderr io.Writer = os.Stderr
)

// secretsCmdScopeFlag is the CLI flag name. Mirrors the
// cmd/apid/handlers_env.go::scopeQueryParam literal — kept as a
// distinct constant so a future rename is a one-line change here
// and one-line change in the handler.
const secretsCmdScopeFlag = "scope"

func cmdSecrets(args []string) int {
	parent, _ := lookupCliCommand("secrets")
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale secrets <list|set|unset|list-all|audit> [args]", "secrets")
		return 1
	}
	switch args[0] {
	case "requirements":
		return cmdSecretRequirements(args[1:])
	case "defaults":
		return cmdSecretDefaults(args[1:])
	case "check":
		return secretsCheck(args[1:])
	case subList:
		return secretsList(args[1:])
	case "set":
		return secretsSet(args[1:])
	case "unset", "rm":
		// production-us hunt #4: every other resource deletes with `rm`
		// (crons, domains, keys, alerts, webhooks), and `secrets rm` was an
		// unknown subcommand.
		return secretsUnset(args[1:])
	case "list-all":
		return secretsListAll(args[1:])
	case "audit":
		return secretsAudit(args[1:])
	case subRotate:
		return secretsRotate(args[1:])
	case "refs":
		return cmdSecretReferences(args[1:])
	case "rotation":
		return cmdSecretRotation(args[1:])
	case "purge-history":
		return secretsPurgeHistory(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown secrets subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "secrets", parent, args[0])
}

// --- list ------------------------------------------------------------------

func secretsList(args []string) int {
	fs := newFlagSet("secrets list", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	scope := fs.String(secretsCmdScopeFlag, "", "env scope filter (defaults to linked project environment; '__all__' returns nested secrets_by_scope)")
	secretClass := fs.String("class", "", "filter by class (persistent, ephemeral or build)")
	deliveryStatus := fs.String("delivery-status", "", "filter runtime-start delivery: delivered, pending, failed, unknown (includes unconfirmed versions), or build-only")
	olderThan := fs.String("older-than", "", "filter secrets not updated within a duration (for example 90d or 2160h)")
	var keys []string
	fs.Func("key", "include an exact secret key name (repeatable)", func(key string) error {
		if problem := api.ValidateSecretKey(key); problem != nil {
			return errors.New(problem.Detail)
		}
		keys = append(keys, key)
		return nil
	})
	watch := fs.Bool("watch", false, "follow changes in secret delivery metadata")
	interval := fs.Duration("interval", 5*time.Second, "poll interval for --watch (1s to 1h)")
	timeout := fs.Duration("timeout", 0, "watch duration; zero watches until interrupted")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	keys = sortedUniqueStrings(keys)
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if err := validateInspectWatchOptions(fs, *watch, false, inspectWatchOptions{interval: *interval, timeout: *timeout}); err != nil {
		return printErr("Invalid secret watch options", err)
	}
	if !validSecretClass(*secretClass) {
		return printErr("Invalid --class", fmt.Errorf("must be %s; got %q", secretClassChoices, *secretClass))
	}
	if !validSecretDeliveryFilter(*deliveryStatus) {
		return printErr("Invalid --delivery-status", errors.New("must be delivered, pending, failed, or unknown"))
	}
	age, err := parseSecretAge(*olderThan)
	if err != nil {
		return printErr("Invalid --older-than", err)
	}
	resolvedApp, appErr := resolveSecretApp(*app)
	if appErr != nil {
		return printErr("Could not resolve app", appErr)
	}
	*app = resolvedApp

	resolvedScope, resolveErr := resolveEnvironmentFlagOrContext(*scope)
	if resolveErr != nil {
		return printErr("Could not read local project context", resolveErr)
	}
	*scope = resolvedScope
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *watch {
		return watchSecretList(client, *app, *scope, *secretClass, *olderThan, *deliveryStatus, age, *interval, *timeout, keys)
	}
	resp, err := client.ListSecretsWithScope(context.Background(), *app, *scope)
	if err != nil {
		return printErr("List failed", err)
	}
	availableKeys := secretMetadataKeys(&resp)
	filterAppSecretListByClass(&resp, *secretClass)
	if age > 0 {
		filterAppSecretListByAge(&resp, time.Now().Add(-age))
	}
	filterAppSecretListByDelivery(&resp, *deliveryStatus)
	filterAppSecretListByKeys(&resp, keys)
	withPlain := *scope != api.EnvScopeAllSentinel && *secretClass == "" && *deliveryStatus == "" && age == 0
	if jsonOutput {
		if withPlain {
			// ADR-20261128195037 §1.5: one listing; plain variables ride
			// beside every existing field.
			return jsonOut(writeJSON(secretListWithPlain{AppSecretListResponse: resp, PlainVariables: plainVariableRows(client, *app, *scope, keys)}))
		}
		return jsonOut(writeJSON(resp))
	}
	code := renderSecretListHuman(*app, *scope, *secretClass, *olderThan, *deliveryStatus, &resp, keys...)
	if *scope != api.EnvScopeAllSentinel {
		printAppRotationDue(context.Background(), client, *app, *scope)
	}
	printRecentConfigGuardVerdict(context.Background(), client, *app, *scope)
	printSecretKeyHints(*app, *scope, secretKeyHints(keys, availableKeys, secretMetadataKeys(&resp)))
	if withPlain {
		printPlainVariables(osStdout, client, *app, *scope, keys)
	}
	return code
}

func renderSecretListHuman(app, scope, class, olderThan, deliveryStatus string, resp *api.AppSecretListResponse, keys ...string) int {
	if !secretListHasRows(resp) {
		_, _ = fmt.Fprintf(osStdout, "Secret metadata count: %d/%d (quota)\n", resp.Count, resp.Quota)
		printEmptySecretList(app, scope, class, olderThan, deliveryStatus, keys...)
		return 0
	}

	if len(keys) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Key filter: %s (exact names)\n", strings.Join(keys, ", "))
	}
	if deliveryStatus != "" {
		_, _ = fmt.Fprintf(osStdout, "Delivery filter: %s (runtime-start delivery only)\n", deliveryStatus)
	}
	printSecretDeliveryOverview(app, scope, resp)

	// ADR-092 PR-B: nested secrets_by_scope vs flat secrets is the
	// discriminated union — render whichever arm the server returned.
	if len(resp.SecretsByScope) > 0 {
		renderSecretsByScope(osStdout, app, resp)
		return 0
	}
	renderFlatSecrets(osStdout, app, resp)
	return 0
}

// renderSecretsByScope emits the `__all__` arm of the secrets-list
// discriminated union: a header summarising the cross-scope total,
// then one section per scope (sorted ASC) listing "<scope>/<key>"
// rows. Extracted from secretsList (commands3.go:85) so the routing
// function stays under the 50-line cap (CLAUDE.md).
//
// Mirror of the env route's nested-map renderer at
// cmd/gregale/commands_inspect.go — same shape, secrets-flavored.
func renderSecretsByScope(w io.Writer, app string, resp *api.AppSecretListResponse) {
	scopes := make([]string, 0, len(resp.SecretsByScope))
	for s, rows := range resp.SecretsByScope {
		if len(rows) > 0 {
			scopes = append(scopes, s)
		}
	}
	sort.Strings(scopes)
	listed := 0
	for _, s := range scopes {
		listed += len(resp.SecretsByScope[s])
	}
	_, _ = fmt.Fprintf(w, "%s: %d/%d secrets (across %d scopes)%s\n",
		app, resp.Count, resp.Quota, len(scopes), uncountedSecretsNote(listed, resp.Count))
	for _, s := range scopes {
		for _, row := range resp.SecretsByScope[s] {
			_, _ = fmt.Fprintf(w, "  %-48s %-10s · %s · %s%s\n", s+"/"+row.Key, secretClassLabel(row.SecretClass),
				secretDeliveryRowLabel(secretClassDeliveryStatus(row.SecretClass, row.DeliveryStatus), row.RuntimeReloadTargetsComplete, row.RuntimeReloadObservations), secretRuntimeReloadLabel(row.DeliveryVersion,
					row.LastRuntimeReloadVersion, row.LastRuntimeReloadProjection, row.LastRuntimeReloadSignal, row.LastRuntimeReloadInstanceID,
					row.RuntimeReloadObservations, row.RuntimeReloadTargetsComplete), secretUpdatedAtSuffix(row.UpdatedAt)+secretValueAgeSuffix(row.ValueChangedAt, time.Now())+secretSyncedSuffix(row.SyncedBy))
		}
	}
}

// uncountedSecretsNote explains rows the plan quota does not count: keys a
// bucket or database binding manages. `env list` printed "0/100 secrets"
// above six GREGALE_S3_* rows (prod hunt r53). More listed rows than the
// cross-scope count can only come from such keys; the count is cross-scope
// and a flat list one scope, so the note names no number.
func uncountedSecretsNote(listed, counted int) string {
	if listed > counted {
		return " (keys set by bucket and database bindings do not count toward the quota)"
	}
	return ""
}

// renderFlatSecrets emits the per-scope arm of the secrets-list
// discriminated union: a header, then one row per secret rendered
// as "<scope>/<key>". An empty Scope (legacy pre-PR-B server rows
// without the column populated) renders as "default" — the same
// server-side collapse that cmd/apid/handlers_secrets.go::scopeFromQuery
// applies, kept symmetric in the CLI for human-readable output.
//
// Extracted from secretsList (commands3.go:85) so the routing
// function stays under the 50-line cap (CLAUDE.md).
func renderFlatSecrets(w io.Writer, app string, resp *api.AppSecretListResponse) {
	_, _ = fmt.Fprintf(w, "%s: %d/%d secrets%s\n", app, resp.Count, resp.Quota, uncountedSecretsNote(len(resp.Secrets), resp.Count))
	for _, s := range resp.Secrets {
		_, _ = fmt.Fprintf(w, "  %-48s %-10s · %s · %s%s\n", scopeOrDefault(s.Scope)+"/"+s.Key, secretClassLabel(s.SecretClass),
			secretDeliveryRowLabel(secretClassDeliveryStatus(s.SecretClass, s.DeliveryStatus), s.RuntimeReloadTargetsComplete, s.RuntimeReloadObservations), secretRuntimeReloadLabel(s.DeliveryVersion,
				s.LastRuntimeReloadVersion, s.LastRuntimeReloadProjection, s.LastRuntimeReloadSignal, s.LastRuntimeReloadInstanceID,
				s.RuntimeReloadObservations, s.RuntimeReloadTargetsComplete), secretUpdatedAtSuffix(s.UpdatedAt)+secretValueAgeSuffix(s.ValueChangedAt, time.Now())+secretSyncedSuffix(s.SyncedBy))
	}
}

// secretSyncedSuffix marks a key a provider sync owns (ADR-20261218082208
// §4); it changes only in the provider or after `env sync detach`.
func secretSyncedSuffix(source string) string {
	if source == "" {
		return ""
	}
	return " · synced from " + source
}

func secretUpdatedAtSuffix(updatedAt string) string {
	if updatedAt == "" {
		return ""
	}
	return " · updated " + updatedAt
}

// secretValueAgeSuffix shows how long ago the value last changed
// (ADR-20261205144951), or nothing when the server did not say.
func secretValueAgeSuffix(valueChangedAt string, now time.Time) string {
	if age := secretValueAge(valueChangedAt, now); age != "" {
		return " · rotated " + age
	}
	return ""
}

// secretValueAge renders when a value last changed as "today", "1 day ago"
// or "N days ago"; "" when the time is missing or unreadable.
func secretValueAge(valueChangedAt string, now time.Time) string {
	changed, err := time.Parse(time.RFC3339, valueChangedAt)
	if valueChangedAt == "" || err != nil {
		return ""
	}
	switch days := int(now.Sub(changed).Hours() / 24); {
	case days <= 0:
		return "today"
	case days == 1:
		return "1 day ago"
	default:
		return fmt.Sprintf("%d days ago", days)
	}
}

// parseSecretAge accepts Go durations plus whole-day values such as 90d.
// A blank value means the caller did not request an age filter.
func parseSecretAge(raw string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	var age time.Duration
	var err error
	if strings.HasSuffix(raw, "d") {
		var days uint64
		days, err = strconv.ParseUint(strings.TrimSuffix(raw, "d"), 10, 64)
		const maxDays = uint64((1<<63 - 1) / int64(24*time.Hour))
		if err == nil && days <= maxDays {
			age = time.Duration(days) * 24 * time.Hour
		} else if err == nil {
			err = fmt.Errorf("day value is too large")
		}
	} else {
		age, err = time.ParseDuration(raw)
	}
	if err != nil || age <= 0 {
		return 0, fmt.Errorf("must be a positive duration such as 90d or 2160h")
	}
	return age, nil
}

func secretUpdatedBefore(updatedAt string, cutoff time.Time) bool {
	updated, ok := parseSecretUpdatedAt(updatedAt)
	return ok && !updated.After(cutoff)
}

func parseSecretUpdatedAt(updatedAt string) (time.Time, bool) {
	if updatedAt == "" {
		return time.Time{}, false
	}
	updated, err := time.Parse(time.RFC3339Nano, updatedAt)
	return updated, err == nil
}

func filterAppSecretListByAge(resp *api.AppSecretListResponse, cutoff time.Time) {
	resp.Count = 0
	if len(resp.SecretsByScope) > 0 {
		for scope, rows := range resp.SecretsByScope {
			filtered := rows[:0]
			for _, row := range rows {
				if secretUpdatedBefore(row.UpdatedAt, cutoff) {
					filtered = append(filtered, row)
				}
			}
			resp.SecretsByScope[scope] = filtered
			resp.Count += len(filtered)
		}
		return
	}
	filtered := resp.Secrets[:0]
	for _, secret := range resp.Secrets {
		if secretUpdatedBefore(secret.UpdatedAt, cutoff) {
			filtered = append(filtered, secret)
		}
	}
	resp.Secrets = filtered
	resp.Count = len(filtered)
}

func filterAccountSecretListByAge(resp *api.ListSecretsForAccountResponse, cutoff time.Time) {
	filtered := resp.Secrets[:0]
	for _, secret := range resp.Secrets {
		if secretUpdatedBefore(secret.UpdatedAt, cutoff) {
			filtered = append(filtered, secret)
		}
	}
	resp.Secrets = filtered
}

// secretClassValues are the classes --class accepts.
var secretClassValues = []string{api.SecretClassPersistent, api.SecretClassEphemeral, api.SecretClassBuild}

const secretClassChoices = "persistent, ephemeral or build"

func validSecretClass(class string) bool {
	return class == "" || api.ValidSecretClass(class)
}

func secretClassLabel(class string) string {
	if class == "" {
		return api.SecretClassPersistent
	}
	return class
}

func filterAppSecretListByClass(resp *api.AppSecretListResponse, class string) {
	if class == "" {
		return
	}
	resp.Count = 0
	if len(resp.SecretsByScope) > 0 {
		for scope, rows := range resp.SecretsByScope {
			filtered := rows[:0]
			for _, row := range rows {
				if secretClassLabel(row.SecretClass) == class {
					filtered = append(filtered, row)
				}
			}
			resp.SecretsByScope[scope] = filtered
			resp.Count += len(filtered)
		}
		return
	}
	filtered := resp.Secrets[:0]
	for _, secret := range resp.Secrets {
		if secretClassLabel(secret.SecretClass) == class {
			filtered = append(filtered, secret)
		}
	}
	resp.Secrets = filtered
	resp.Count = len(filtered)
}

// secretDeliveryRowLabel is secretDeliveryLabel for a listed row. A failure
// with no instance running was recorded by a boot that never started, often a
// crashing first deploy; "delivery failed" alone read as a broken secret on a
// worker that later connected fine (agent eval 2026-11-23, voting-app P10).
func secretDeliveryRowLabel(status string, targetsComplete bool, targets []api.SecretRuntimeReloadObservation) string {
	if secretFailedWithoutInstance(status, targetsComplete, targets) {
		return "delivery failed on a boot that did not start (none running now)"
	}
	return secretDeliveryLabel(status)
}

// secretFailedWithoutInstance reports a failed delivery while the complete
// list of active instances is empty.
func secretFailedWithoutInstance(status string, targetsComplete bool, targets []api.SecretRuntimeReloadObservation) bool {
	return status == "failed" && targetsComplete && len(targets) == 0
}

func secretDeliveryLabel(status string) string {
	switch status {
	case "":
		return "delivery unknown"
	case secretDeliveryBuildOnly:
		return "builds only, never delivered to the app"
	}
	return "delivery " + status
}

func secretRuntimeReloadLabel(currentVersion, observedVersion int64, projection, signal, instanceID string, observations []api.SecretRuntimeReloadObservation, targetsComplete ...bool) string {
	if len(targetsComplete) > 0 && targetsComplete[0] {
		return secretRuntimeReloadTargetsLabel(currentVersion, observations)
	}
	if len(observations) > 0 {
		current, stale, sent, queued, unchanged, failed, startup := 0, 0, 0, 0, 0, 0, 0
		appApplied, appFailed, appAckStale := 0, 0, 0
		var failedInstances []string
		var appFailedInstances []string
		var staleAppAckInstances []string
		for _, observation := range observations {
			if observation.Version == currentVersion {
				current++
				switch {
				case observation.Projection == "unchanged":
					unchanged++
				case observation.Projection == "updated" && observation.Signal == "sent":
					sent++
				case observation.Projection == "updated" && observation.Signal == "queued":
					queued++
				case observation.Projection == "updated" && observation.Signal == "not_attempted":
					startup++
				}
			} else {
				stale++
			}
			if observation.Projection == "failed" || observation.Signal == "failed" {
				failed++
				failedInstances = append(failedInstances, observation.InstanceID)
			}
			if observation.ApplicationAckVersion > 0 {
				if observation.ApplicationAckVersion != currentVersion {
					appAckStale++
					staleAppAckInstances = append(staleAppAckInstances, observation.InstanceID)
				} else if observation.ApplicationAck == "applied" {
					appApplied++
				} else if observation.ApplicationAck == "failed" {
					appFailed++
					appFailedInstances = append(appFailedInstances, observation.InstanceID)
				}
			}
		}
		label := fmt.Sprintf("runtime status: %d active reports (%d current: %d sent, %d queued, %d unchanged; %d stale",
			len(observations), current, sent, queued, unchanged, stale)
		if startup > 0 {
			label += fmt.Sprintf("; %d received at startup", startup)
		}
		if failed > 0 {
			label += fmt.Sprintf(", %d failed: %s", failed, strings.Join(failedInstances, ","))
		}
		if appApplied+appFailed+appAckStale > 0 {
			label += fmt.Sprintf("; app ack: %d applied, %d failed, %d stale", appApplied, appFailed, appAckStale)
			if appAckStale > 0 {
				label += " (" + strings.Join(staleAppAckInstances, ",") + ")"
			}
			if appFailed > 0 {
				label += " (" + strings.Join(appFailedInstances, ",") + ")"
			}
		} else {
			label += "; app ack unknown"
		}
		return label + ")"
	}
	if observedVersion == 0 {
		return "runtime status unknown"
	}
	var label string
	if observedVersion != currentVersion {
		label = fmt.Sprintf("runtime status stale (v%d)", observedVersion)
	} else {
		switch {
		case projection == "failed":
			label = "runtime file update failed"
		case projection == "unchanged":
			label = "runtime file unchanged"
		case projection == "updated" && signal == "sent":
			label = "runtime file updated; signal sent"
		case projection == "updated" && signal == "queued":
			label = "runtime file updated; signal queued"
		case projection == "updated" && signal == "not_attempted":
			label = "runtime file updated; received at startup"
		case projection == "updated" && signal == "failed":
			label = "runtime file updated; signal failed"
		default:
			label = "runtime status unknown"
		}
	}
	if instanceID != "" {
		label += " (" + instanceID + ")"
	}
	return label
}

func secretRuntimeReloadTargetsLabel(currentVersion int64, targets []api.SecretRuntimeReloadObservation) string {
	eligible, disabled, unknown, reported, eligibleReported, current, appApplied, appFailed := 0, 0, 0, 0, 0, 0, 0, 0
	for _, target := range targets {
		switch target.ReloadSupport {
		case "enabled":
			eligible++
		case "disabled":
			disabled++
		case "unknown":
			unknown++
		}
		if !target.Reported {
			continue
		}
		reported++
		if target.ReloadSupport == "enabled" {
			eligibleReported++
		}
		if target.Version == currentVersion {
			current++
		}
		if target.ApplicationAckVersion == currentVersion && target.ApplicationAck == "applied" {
			appApplied++
		} else if target.ApplicationAckVersion == currentVersion && target.ApplicationAck == "failed" {
			appFailed++
		}
	}
	missing := eligible - eligibleReported
	label := fmt.Sprintf("runtime status: %d active authorized (%d reload-enabled, %d reported, %d missing; %d current", len(targets), eligible, reported, missing, current)
	if disabled > 0 || unknown > 0 {
		label += fmt.Sprintf("; reload support: %d disabled, %d unknown", disabled, unknown)
	}
	label += fmt.Sprintf("; app ack: %d applied, %d failed)", appApplied, appFailed)
	return label
}

// --- set -------------------------------------------------------------------

func secretsSet(args []string) int {
	fs := newFlagSet("secrets set", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "validate input and preview the operation without API requests or changes")
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	interactive := fs.Bool("interactive", false, "enter secrets with hidden values and review before saving")
	fromStdin := fs.Bool("from-stdin", false, "read KEY=VALUE pairs from stdin (one per line)")
	file := fs.String("file", "", "read KEY=VALUE pairs from a private file")
	scope := fs.String(secretsCmdScopeFlag, "", "env scope to write into (defaults to linked project environment)")
	secretClass := fs.String("class", "", "delivery class (persistent, ephemeral or build; omitted updates preserve the class)")
	buildOnly := fs.Bool("build-only", false, "same as --class build: only builds read the secret; the running app never receives it")
	waitForAck := fs.Bool("wait-for-ack", false, "wait for application acknowledgements for every updated key")
	timeout := fs.Duration("timeout", 2*time.Minute, "with --wait-for-ack: maximum restart and acknowledgement wait after saving values")
	restart := fs.Bool("restart", false, "restart app with the updated secrets")
	noGuard := fs.Bool("no-guard", false, "do not open a config guard for this change (ADR-1451)")
	plain := fs.Bool("plain", false, "store KEY=VALUE as a readable, non-secret variable instead of a sealed secret")
	rotateEvery := fs.String("rotate-every", "", "also set a rotation policy for each key, such as 90d (ADR-20261205144951)")
	orderedArgs, err := reorderSecretsSetArgs(args)
	if err != nil {
		return printErr("Invalid secret input", err)
	}
	if err := fs.Parse(orderedArgs); err != nil {
		return 1
	}
	// A leading word without "=" is no KEY=VALUE pair; it is the app, as in
	// `secrets list h14-py`. `secrets set h14-py FOO=bar` answered only "no
	// linked Gregale project context" on production-us rc.294 (Hunt 14 H14-64).
	positionals := fs.Args()
	if len(positionals) > 0 && !strings.Contains(positionals[0], "=") && api.ValidAppSlug(positionals[0]) {
		if err := mergeLeadingSlug(app, positionals[0]); err != nil {
			return printErr("Invalid arguments", err)
		}
		positionals = positionals[1:]
	}
	timeoutSpecified := false
	fileSpecified := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "file" {
			fileSpecified = true
		}
		if f.Name == "timeout" {
			timeoutSpecified = true
		}
	})
	if *timeout <= 0 || (timeoutSpecified && !*waitForAck) {
		return printErr("Invalid secret wait options", errors.New("--timeout applies only with --wait-for-ack (add it to wait for the restart and acknowledgements); --restart alone does not wait"))
	}
	if fileSpecified && (strings.TrimSpace(*file) == "" || *fromStdin || *interactive || len(positionals) != 0) {
		return printErr("Invalid secret input", errors.New("--file requires a non-empty path and cannot be combined with --from-stdin, --interactive, or positional KEY=VALUE pairs"))
	}
	resolvedApp, appErr := resolveSecretApp(*app)
	if appErr != nil {
		return printErr("Could not resolve app", appErr)
	}
	appSource := targetValueSource(*app, resolvedApp)
	*app = resolvedApp
	rotateDays, rotateErr := parseRotateEveryFlag(*rotateEvery)
	if rotateErr != nil {
		return printErr("Invalid --rotate-every", rotateErr)
	}
	if *plain {
		if *fromStdin || *interactive || fileSpecified || *secretClass != "" || *buildOnly || *waitForAck || *restart || *dryRun || rotateDays > 0 {
			return printErr("Invalid --plain", errors.New("--plain takes KEY=VALUE arguments only; it cannot be combined with --file, --from-stdin, --interactive, --class, --build-only, --wait-for-ack, --restart, --rotate-every or --dry-run"))
		}
		return setPlainVariables(*app, *scope, positionals)
	}

	if *buildOnly {
		if *secretClass != "" && *secretClass != api.SecretClassBuild {
			return printErr("Invalid secret class", errors.New("--build-only cannot be combined with --class "+*secretClass))
		}
		*secretClass = api.SecretClassBuild
	}
	if !validSecretClass(*secretClass) {
		return printErr("Invalid secret class", errors.New("--class must be "+secretClassChoices))
	}
	if *secretClass == api.SecretClassBuild && *waitForAck {
		// No workload receives a build-only secret, so none acknowledges it.
		return printErr("Invalid secret wait options", errors.New("--wait-for-ack does not apply to build-only secrets: the app never receives them"))
	}
	if *interactive {
		if *fromStdin || len(positionals) != 0 || *restart || *dryRun || *waitForAck || timeoutSpecified || rotateDays > 0 {
			return printErr("Invalid interactive secret flags", errors.New("--interactive takes no KEY=VALUE pairs, --from-stdin, --restart, --dry-run, --wait-for-ack, --timeout, or --rotate-every; the flow offers a restart after saving, and gregale secrets rotation set adds a policy"))
		}
		return secretsSetInteractive(*app, *scope, *secretClass)
	}
	resolvedScope, resolveErr := resolveEnvironmentFlagOrContext(*scope)
	if resolveErr != nil {
		return printErr("Could not read local project context", resolveErr)
	}
	scopeSource := targetValueSource(*scope, resolvedScope)
	*scope = resolvedScope

	pairs := []secretsPair{}
	if fileSpecified {
		var err error
		pairs, err = readSecretsFile(*file)
		if err != nil {
			return printErr("Could not read secrets file", err)
		}
	} else if *fromStdin {
		if len(positionals) != 0 {
			return printErr("Invalid secret input", errors.New("--from-stdin takes no positional KEY=VALUE pairs"))
		}
		// The line cap fits SecretValueMaxBytes at Scale plus the key name;
		// a longer line fails here with the cap named.
		scanner := newKeyValueScanner(bufio.NewScanner(osStdin))
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			// Errors name the line number only: a malformed line may hold a
			// secret value, so it is never echoed (#6662).
			p, err := parseDotenvLine(line)
			if err != nil {
				return printErr("Invalid secret input", fmt.Errorf("stdin line %d: %w", lineNo, err))
			}
			pairs = append(pairs, p)
		}
		if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
			return printErr("Could not read stdin", keyValueScanErr(err))
		}
	} else {
		for i, a := range positionals {
			p, err := parseSecretsPair(a)
			if err != nil {
				return printErr("Invalid secret input", fmt.Errorf("argument %d: %w", i+1, err))
			}
			pairs = append(pairs, p)
		}
	}
	if len(pairs) == 0 {
		return printErr("Invalid secret input", errors.New("at least one KEY=VALUE pair is required"))
	}
	// Validate the complete batch before authenticating or issuing a PUT.
	// SetSecretWithScope writes one key per request, so discovering an invalid
	// later key after the first request would otherwise leave a partial update.
	for _, p := range pairs {
		if problem := api.ValidateSecretKey(p.Key); problem != nil {
			// Keep the secret_invalid_key Problem a PUT would return, so
			// JSON consumers route on the same code (#6662).
			return printErr(problem.Title, &APIError{Problem: *problem})
		}
		// An empty value failed only at its own PUT, after the keys before it
		// were saved: `env set A=1 B= C=2` saved A, never C, and reported an
		// unconfirmed partial write (prod hunt r48). The size cap stays with
		// the server, which knows the plan.
		if problem := (api.PutAppSecretRequest{Value: p.Value}).Validate(0); problem != nil {
			problem.Detail = p.Key + ": " + problem.Detail
			return printErr(problem.Title, &APIError{Problem: *problem})
		}
	}

	if *dryRun {
		keys := make([]string, len(pairs))
		for i, pair := range pairs {
			keys[i] = pair.Key
		}
		return previewSecrets("set", *app, *scope, appSource, scopeSource, keys, *secretClass, *restart, *waitForAck, *timeout)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *noGuard {
		client = client.WithoutConfigGuard()
	}

	printMutationTarget(*app, *scope, appSource, scopeSource)
	code := writeSecretsPairs(context.Background(), client, *app, pairs, *scope, *secretClass, *restart, secretSetWaitOptions{enabled: *waitForAck, timeout: *timeout})
	if code != 0 || rotateDays == 0 {
		return code
	}
	keys := make([]string, len(pairs))
	for i, pair := range pairs {
		keys[i] = pair.Key
	}
	return setRotationPolicies(context.Background(), client, "", api.SecretRotationTarget{App: *app, Scope: *scope}, keys, rotateDays)
}

// secretsBecomingBuildOnly names the keys being set build-only that the app
// receives today. It is advisory: a failed lookup names none.
func secretsBecomingBuildOnly(ctx context.Context, client *Client, app, scope string, pairs []secretsPair) []string {
	resp, err := client.ListSecretsWithScope(ctx, app, scope)
	if err != nil {
		return nil
	}
	delivered := map[string]bool{}
	for _, secret := range resp.Secrets {
		if secret.Scope == scopeOrDefault(scope) && secretClassLabel(secret.SecretClass) != api.SecretClassBuild {
			delivered[secret.Key] = true
		}
	}
	var keys []string
	for _, pair := range pairs {
		if delivered[pair.Key] {
			keys = append(keys, pair.Key)
		}
	}
	return keys
}

// warnBuildOnlySecrets says what build-only means, and when a secret the app
// receives stops reaching it (ADR-20261209114649): the change applies on the
// next deploy or restart, it does not block.
func warnBuildOnlySecrets(pairs []secretsPair, becoming []string) {
	if len(becoming) > 0 {
		PrintWarn(osStderr, "now build-only: %s; running instances keep the value until they restart (next cold wake, deploy or --restart), then the app stops receiving it", strings.Join(becoming, ", "))
	}
	keys := make([]string, len(pairs))
	for i, pair := range pairs {
		keys[i] = pair.Key
	}
	_, _ = fmt.Fprintf(osStderr, "Build-only: builds read %s through Compose build.secrets; the app never receives it.\n", strings.Join(keys, ", "))
}

// warnPlatformOwnedEnvKey says when a saved key never reaches the app as
// set: guest-init stamps PORT (ADR-053) and the FAAS_* identity variables over
// customer values, so PORT=9999 was accepted and silently ignored on
// production-us rc.294 (Hunt 14 H14-44).
func warnPlatformOwnedEnvKey(key string) {
	if note := platformOwnedEnvKeyNote(key); note != "" {
		PrintWarn(osStderr, "%s", note)
	}
}

// platformOwnedEnvKeyNote is warnPlatformOwnedEnvKey's text, or "" for a key
// the app receives as set.
func platformOwnedEnvKeyNote(key string) string {
	switch {
	case key == "PORT":
		return "PORT is saved but ignored: Gregale sets it at runtime to the port the app must listen on"
	case api.IsPlatformIdentityEnvKey(key):
		return key + " is saved but ignored: Gregale sets it at runtime to the workload's identity"
	}
	return ""
}

func writeSecretsPairs(ctx context.Context, client *Client, app string, pairs []secretsPair, scope, secretClass string, restart bool, waitOptions ...secretSetWaitOptions) int {
	var becomingBuildOnly []string
	if secretClass == api.SecretClassBuild {
		becomingBuildOnly = secretsBecomingBuildOnly(ctx, client, app, scope, pairs)
	}
	keys := make([]string, 0, len(pairs))
	for _, p := range pairs {
		if err := client.SetSecretWithScopeAndClass(ctx, app, p.Key, p.Value, scope, secretClass); err != nil {
			if len(keys) > 0 {
				return printConfigurationPartialError("Set "+p.Key+" failed", err, app, scope, "Secret values saved for the confirmed keys; the failing write was not confirmed.", keys, "")
			}
			return printErr("Set "+p.Key+" failed", err)
		}
		keys = append(keys, p.Key)
		if !jsonOutput {
			PrintOK(osStdout, "%s set (scope=%s)", p.Key, scopeOrDefault(scope))
			warnPlatformOwnedEnvKey(p.Key)
		}
	}
	if secretClass == api.SecretClassBuild {
		warnBuildOnlySecrets(pairs, becomingBuildOnly)
	}
	printConfigGuardNotice(ctx, client, app, scope)
	if len(waitOptions) > 0 && waitOptions[0].enabled {
		return finishSecretSetWait(ctx, client, app, scope, keys, restart, waitOptions[0].timeout)
	}

	// Move 1 PR-A: post-write quota stamp. After every successful
	// set, follow up with a ListSecrets and print "<slug>: N/M
	// secrets" so the customer knows how close they are to the
	// per-app cap (Free 8 / Hobby 25 / Pro 50 / Scale 100, in
	// pkg/api/limits.go's SecretCountMax). The cap is looked up
	// from /v1/account's plan via the local limits table — no
	// server round-trip beyond the one already needed for the
	// ListSecrets count.
	//
	// Failure here is non-fatal: the PUT already succeeded, so we
	// log and move on rather than masking the success with a
	// quota-stamp error. Three modes:
	//
	//   - both succeed   → "<slug>: N/M secrets"
	//   - ListSecrets OK, plan unknown → "<slug>: N secrets" (no cap)
	//   - ListSecrets fails → no stamp (can't compute N without it)
	//
	// ADR-092 PR-B: stamp counts across all scopes (per-app-across
	// scopes posture — pkg/api/limits.go::SecretCountMax doc). Pass
	// scope="" to ListSecretsWithScope for the cross-scope total.
	if !jsonOutput {
		printSecretsQuotaStamp(ctx, client, app, scope)
	}
	if restart {
		wakeID, parked, err := restartAfterSecretChange(ctx, client, app, scope)
		if err != nil {
			return printConfigurationPartialError("Restart failed", err, app, scope, "All requested secret values were saved; restart was not confirmed.", keys, "")
		}
		if parked {
			if jsonOutput {
				return jsonOut(writeJSON(secretsSetReceipt{
					App: app, Status: "updated", Scope: scopeOrDefault(scope), Keys: keys,
					Warnings: []string{parkedSecretChangeNote},
				}))
			}
			PrintOK(osStdout, "%s", parkedSecretChangeNote)
			return 0
		}
		if err := waitSecretRestart(ctx, client, app, wakeID); err != nil {
			return printConfigurationPartialError("Restart failed", err, app, scope, "All requested secret values were saved; the restart did not complete.", keys, "")
		}
		if jsonOutput {
			return jsonOut(writeJSON(secretsSetReceipt{
				App: app, Status: "updated", Scope: scopeOrDefault(scope), Keys: keys,
				RestartRequested: true, WakeID: wakeID,
			}))
		}
		PrintOK(osStdout, "Restart requested after secret update (wake_id=%s)", wakeID)
		printSecretUpdateNextSteps(app, scope, wakeID, keys...)
		return 0
	}
	if jsonOutput {
		return jsonOut(writeJSON(secretsSetReceipt{
			App: app, Status: "updated", Scope: scopeOrDefault(scope), Keys: keys,
			Warnings: []string{"Updated secrets apply on the next cold wake; running instances keep their current environment. Use --restart to apply now."},
		}))
	}
	PrintWarn(osStdout, "Updated secrets apply on the next cold wake; running instances keep their current environment. Use --restart to apply now.")
	printSecretUpdateNextSteps(app, scope, "", keys...)
	return 0
}

type secretsSetReceipt struct {
	App                      string           `json:"app"`
	Status                   string           `json:"status"`
	Scope                    string           `json:"scope"`
	Keys                     []string         `json:"keys"`
	RestartRequested         bool             `json:"restart_requested"`
	WakeID                   string           `json:"wake_id,omitempty"`
	Warnings                 []string         `json:"warnings,omitempty"`
	WaitForAckRequested      bool             `json:"wait_for_ack_requested,omitempty"`
	AcknowledgementStatus    string           `json:"acknowledgement_status,omitempty"`
	AcknowledgedKeys         []string         `json:"acknowledged_keys,omitempty"`
	InstanceID               string           `json:"instance_id,omitempty"`
	ObservedDeliveryVersions map[string]int64 `json:"observed_delivery_versions,omitempty"`
}

// reorderSecretsSetArgs keeps the documented "KEY=VALUE ... [flags]" form
// compatible with Go's flag package, which otherwise stops parsing at the
// first assignment. Only this command's known flags are moved; every other
// token remains positional and is validated before any secret is written.
func reorderSecretsSetArgs(args []string) ([]string, error) {
	flags := make([]string, 0, len(args))
	pairs := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pairs = append(pairs, args[i+1:]...)
			break
		}
		switch {
		case a == "--app" || a == "-app" || a == "--scope" || a == "-scope" || a == "--class" || a == "-class" || a == "--file" || a == "-file" ||
			a == "--rotate-every" || a == "-rotate-every":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%s requires a value", a)
			}
			flags = append(flags, a, args[i+1])
			i++
		case a == "--timeout" || a == "-timeout":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%s requires a value", a)
			}
			flags = append(flags, a, args[i+1])
			i++
		case strings.HasPrefix(a, "--app=") || strings.HasPrefix(a, "-app=") ||
			strings.HasPrefix(a, "--file=") || strings.HasPrefix(a, "-file=") ||
			strings.HasPrefix(a, "--scope=") || strings.HasPrefix(a, "-scope=") ||
			strings.HasPrefix(a, "--class=") || strings.HasPrefix(a, "-class=") ||
			strings.HasPrefix(a, "--rotate-every=") || strings.HasPrefix(a, "-rotate-every=") ||
			strings.HasPrefix(a, "--timeout=") || strings.HasPrefix(a, "-timeout=") ||
			a == "--interactive" || a == "-interactive" ||
			strings.HasPrefix(a, "--interactive=") || strings.HasPrefix(a, "-interactive=") ||
			a == "--from-stdin" || a == "-from-stdin" ||
			strings.HasPrefix(a, "--from-stdin=") || strings.HasPrefix(a, "-from-stdin=") ||
			a == "--dry-run" || a == "-dry-run" ||
			strings.HasPrefix(a, "--dry-run=") || strings.HasPrefix(a, "-dry-run=") ||
			a == "--restart" || a == "-restart" ||
			strings.HasPrefix(a, "--restart=") || strings.HasPrefix(a, "-restart=") ||
			a == "--wait-for-ack" || a == "-wait-for-ack" ||
			strings.HasPrefix(a, "--wait-for-ack=") || strings.HasPrefix(a, "-wait-for-ack="):
			flags = append(flags, a)
		case strings.HasPrefix(a, "-") && a != "-":
			// No KEY or KEY=VALUE starts with "-", so this is a flag the
			// command does not define. Hand it to the flag parser, which
			// names it; left among the keys, `unset KEY --yes` reported
			// "Invalid secret key" without saying which (hunt #10, H10-85).
			flags = append(flags, a)
		default:
			pairs = append(pairs, a)
		}
	}
	return append(flags, pairs...), nil
}

// printSecretsQuotaStamp prints "<app>: N/M secrets" after a
// successful secrets set. Both inputs come from cheap GET endpoints;
// failure is silent. Pulled out so the failure-mode logic stays out
// of secretsSet's body.
//
// scope is the customer's --scope flag value; the stamp calls
// ListSecretsWithScope with scope="" to get the cross-scope total
// (the per-app SecretCountMax counts across all scopes — see
// pkg/api/limits.go).
//
// ADR-092 PR-B: the cross-scope total is `list.Count`, NOT
// `len(list.Secrets)`. The scope="" query collapses server-side to
// "default" (handlers_secrets.go::scopeFromQuery), so `Secrets`
// only contains the default-scope rows — the prod/staging rows
// silently drop. `list.Count` is the server-side cross-scope total
// (handlers_secrets.go::listSecrets calls CountAppSecrets across
// every scope). Using `len(list.Secrets)` would under-report for
// any customer with non-default-scope rows.
func printSecretsQuotaStamp(ctx context.Context, client *api.Client, app, scope string) {
	_ = scope // accepted for symmetry with secretsSet; the stamp itself
	// always reads the cross-scope total.
	list, err := client.ListSecretsWithScope(ctx, app, "")
	if err != nil {
		return
	}
	used := list.Count
	if acct, err := client.Whoami(ctx); err == nil {
		if l, ok := api.LimitsFor(api.Plan(acct.Plan)); ok && l.SecretCountMax > 0 {
			_, _ = fmt.Fprintf(osStdout, "%s: %d/%d secrets\n", app, used, l.SecretCountMax)
			return
		}
	}
	_, _ = fmt.Fprintf(osStdout, "%s: %d secrets\n", app, used)
}

type secretsPair struct {
	Key   string
	Value string
}

// parseSecretsPair splits KEY=VALUE. The first '=' is the split point, so
// values may contain more '=' (e.g. base64 'A=B=C'). Empty KEY is rejected.
func parseSecretsPair(s string) (secretsPair, error) {
	i := strings.IndexByte(s, '=')
	if i <= 0 {
		return secretsPair{}, errors.New("expected KEY=VALUE; a bare KEY has no value to store")
	}
	key := s[:i]
	value := s[i+1:]
	if key == "" {
		return secretsPair{}, errors.New("expected KEY=VALUE; the KEY is empty")
	}
	return secretsPair{Key: key, Value: value}, nil
}

// joinDotenvQuotedLines reads the rest of a quoted value that spans lines, as
// dotenv allows: a PEM key pasted as KEY="-----BEGIN ...\n...\n-----END ..."
// was refused at its second line, so RSA keys had to be set one by one (boa
// multi-service deploy, 2026-11-21); `env push -f` still refused it (prod
// hunt r53). lineNo advances past the lines read; errors name the first.
func joinDotenvQuotedLines(scanner *bufio.Scanner, line string, lineNo *int) (string, error) {
	quote, open := dotenvOpenQuote(line)
	if !open {
		return line, nil
	}
	startLine := *lineNo
	var value strings.Builder
	value.WriteString(line)
	for scanner.Scan() {
		*lineNo++
		next := strings.TrimRight(scanner.Text(), "\r")
		value.WriteByte('\n')
		value.WriteString(next)
		if dotenvContinuationCloses(next, quote) {
			return strings.TrimRight(value.String(), " \t"), nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", keyValueScanErr(err)
	}
	return "", fmt.Errorf("line %d: quoted value has no closing %c", startLine, quote)
}

// readSecretsFile loads the KEY=VALUE input used by deploy's
// --secrets-file flag. The file is deliberately parsed before any network
// mutation so a typo cannot create an app and leave the first deploy without
// its configuration. Values never appear in returned errors or diagnostics.
func readSecretsFile(path string) ([]secretsPair, error) {
	f, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	scanner := newKeyValueScanner(bufio.NewScanner(f))
	pairs := make([]secretsPair, 0, 8)
	seen := make(map[string]struct{})
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		startLine := lineNo
		line, err := joinDotenvQuotedLines(scanner, line, &lineNo)
		if err != nil {
			return nil, err
		}
		pair, parseErr := parseDotenvLine(line)
		if parseErr != nil {
			return nil, fmt.Errorf("line %d: %w", startLine, parseErr)
		}
		if _, ok := seen[pair.Key]; ok {
			return nil, fmt.Errorf("line %d: duplicate secret key %s", startLine, pair.Key)
		}
		if problem := api.ValidateSecretKey(pair.Key); problem != nil {
			return nil, fmt.Errorf("line %d: %s", startLine, problem.Detail)
		}
		seen[pair.Key] = struct{}{}
		pairs = append(pairs, pair)
	}
	if err := scanner.Err(); err != nil {
		return nil, keyValueScanErr(err)
	}
	if len(pairs) == 0 {
		return nil, errors.New("no KEY=VALUE pairs found")
	}
	return pairs, nil
}

// dotenvOpenQuote reports whether a KEY=VALUE line opens a quoted value it
// does not close, so the value continues on the following lines.
func dotenvOpenQuote(line string) (byte, bool) {
	i := strings.IndexByte(line, '=')
	if i <= 0 {
		return 0, false
	}
	value := line[i+1:]
	if value == "" || value[0] != '"' && value[0] != '\'' {
		return 0, false
	}
	// A quote closed before a trailing ` # comment` closes the value on this
	// line: `URL="x" # note` was read as an unterminated multi-line value
	// (prod hunt r48).
	return value[0], dotenvClosingQuote(value) < 0
}

// dotenvContinuationCloses reports whether a continuation line of a
// multi-line quoted value closes it: it ends in the closing quote, or the
// closing quote is followed only by a ` # comment` (a PEM whose last line is
// `-----END KEY-----" # prod key` was refused as unclosed).
func dotenvContinuationCloses(line string, quote byte) bool {
	if dotenvClosesQuote(strings.TrimRight(line, " \t"), quote) {
		return true
	}
	end := dotenvClosingQuote(string(quote) + line)
	return end > 0 && strings.HasPrefix(strings.TrimSpace(line[end:]), "#")
}

// dotenvClosesQuote reports whether s ends with an unescaped closing quote.
// Single-quoted values have no escapes; in double-quoted ones a quote
// preceded by an odd number of backslashes is part of the value.
func dotenvClosesQuote(s string, quote byte) bool {
	if s == "" || s[len(s)-1] != quote {
		return false
	}
	if quote == '\'' {
		return true
	}
	backslashes := 0
	for i := len(s) - 2; i >= 0 && s[i] == '\\'; i-- {
		backslashes++
	}
	return backslashes%2 == 0
}

// setDeploySecrets seals a validated secret bundle after CreateApp and before
// the deployment upload. It is intentionally separate from secretsSet: deploy
// must not perform the extra list/quota reads or print one line per key, and
// JSON deploys must keep stdout as a single receipt.
func setDeploySecretsWithScope(ctx context.Context, client *Client, app string, pairs []secretsPair, scope string) error {
	for _, pair := range pairs {
		if err := client.SetSecretWithScope(ctx, app, pair.Key, pair.Value, scope); err != nil {
			return fmt.Errorf("set %s: %w", pair.Key, err)
		}
	}
	return nil
}

// projectDeployInitialSecrets keeps the bundle in the request for the reviewed
// selection, so the server can seal it before any builds are enqueued. Each
// key goes only to the selected services that name it (owners); a key no
// service names goes to every selected service, as before.
func projectDeployInitialSecrets(workloads []api.PlanWorkload, pairs []secretsPair, owners projectSecretOwners) api.ProjectInitialSecrets {
	if len(pairs) == 0 {
		return nil
	}
	values := make(api.ProjectInitialSecrets)
	for _, workload := range workloads {
		if workload.Name == "" {
			continue
		}
		for _, pair := range pairs {
			if !owners.targets(workload.Name, pair.Key) {
				continue
			}
			if values[workload.Name] == nil {
				values[workload.Name] = make(map[string]string, len(pairs))
			}
			values[workload.Name][pair.Key] = pair.Value
		}
	}
	return values
}

// projectSecretOwners maps an environment key to the services (lower-case
// workload names) that name it. A --secrets-file used to write every key to
// every selected service, so `deploy --project --only a` handed service b's
// credentials to a (boa multi-service deploy, 2026-11-21). The selection's
// plan lists only the selected services, so the owners also come from a scan
// of the local source, which sees every service. Nil targets everything.
type projectSecretOwners map[string]map[string]bool

func (o projectSecretOwners) targets(workload, key string) bool {
	owners := o[key]
	return len(owners) == 0 || owners[strings.ToLower(workload)]
}

// skipped lists, per key, the selected services a key does not go to.
func (o projectSecretOwners) skipped(workloads []api.PlanWorkload, pairs []secretsPair) map[string][]string {
	out := map[string][]string{}
	for _, pair := range pairs {
		for _, workload := range workloads {
			if workload.Name != "" && !o.targets(workload.Name, pair.Key) {
				out[pair.Key] = append(out[pair.Key], workload.Name)
			}
		}
	}
	return out
}

// projectSecretOwnersFor reads which services name each key: the plan's
// selected services, plus every service a scan of sourceDir finds. A scan
// failure leaves the plan's view, which is the selection only.
func projectSecretOwnersFor(sourceDir string, workloads []api.PlanWorkload) projectSecretOwners {
	owners := projectSecretOwners{}
	add := func(name string, keys ...[]string) {
		for _, group := range keys {
			for _, key := range group {
				if owners[key] == nil {
					owners[key] = map[string]bool{}
				}
				owners[key][strings.ToLower(name)] = true
			}
		}
	}
	for _, workload := range workloads {
		add(workload.Name, workload.EnvKeys, workload.RequiredEnvKeys)
	}
	if sourceDir != "" {
		if scan, err := reposcan.Scan(os.DirFS(sourceDir)); err == nil {
			for _, workload := range scan.Workloads {
				add(workload.Name, workload.EnvKeys)
			}
		}
	}
	return owners
}

// setProjectDeploySecrets preserves the legacy direct-write helper for callers
// that already have saved apps. Deploy itself sends the bundle during apply.
func setProjectDeploySecrets(ctx context.Context, client *Client, workloads []api.PlanWorkload, pairs []secretsPair) (int, error) {
	return setProjectDeploySecretsWithScope(ctx, client, workloads, pairs, "")
}

func setProjectDeploySecretsWithScope(ctx context.Context, client *Client, workloads []api.PlanWorkload, pairs []secretsPair, scope string) (int, error) {
	seen := make(map[string]struct{}, len(workloads))
	configured := 0
	for _, workload := range workloads {
		app := strings.TrimSpace(workload.Name)
		if app == "" {
			continue
		}
		key := strings.ToLower(app)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if err := setDeploySecretsWithScope(ctx, client, app, pairs, scope); err != nil {
			return configured, fmt.Errorf("workload %s: %w", app, err)
		}
		configured++
	}
	return configured, nil
}

// --- unset -----------------------------------------------------------------

func secretsUnset(args []string) int {
	fs := newFlagSet("secrets unset", flag.ContinueOnError)
	interactive := fs.Bool("interactive", false, "choose a secret and confirm removal")
	dryRun := fs.Bool("dry-run", false, "validate input and preview the operation without API requests or changes")
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	scope := fs.String(secretsCmdScopeFlag, "", "env scope to delete from (defaults to linked project environment)")
	waitForAck := fs.Bool("wait-for-ack", false, "wait until every active authorized runtime confirms it removed the secret")
	timeout := fs.Duration("timeout", 2*time.Minute, "maximum time to wait for runtime acknowledgements")
	restart := fs.Bool("restart", false, "restart the app so running instances drop the removed secret now")
	purgeHistory := fs.Bool("purge-history", false, "also delete the key's retained earlier values (kept 30 days for rollback), e.g. after a leak")
	noGuard := fs.Bool("no-guard", false, "do not open a config guard for this change (ADR-1451)")
	plain := fs.Bool("plain", false, "remove plain (readable) variables instead of sealed secrets")
	// Unset names its keys and does not prompt; --yes, which scripts and
	// agents pass to every removal, used to fail as an unknown flag (prod
	// hunt r54/r55).
	_ = fs.Bool("yes", false, "accepted for scripts; removing named keys does not prompt")
	orderedArgs, err := reorderSecretsSetArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "secret unset:", err)
		return 1
	}
	if err := fs.Parse(orderedArgs); err != nil {
		return 1
	}
	// A leading app slug names the app, as `secrets set <slug> KEY=VALUE`
	// does; `secrets rm h14-py H14_SWEEP` answered only "no linked Gregale
	// project context" on production-us rc.297 (Hunt 14 H14-86). Keys may be
	// lower-case since ADR-20261128195037, so a leading all-lower-case slug
	// followed by more words is the app, unless --app or a linked checkout
	// already names a different one (then it is a key).
	positionals := fs.Args()
	if len(positionals) > 1 && leadingWordNamesApp(fs, *app, positionals[0]) {
		if err := mergeLeadingSlug(app, positionals[0]); err != nil {
			return printErr("Invalid arguments", err)
		}
		positionals = positionals[1:]
	}
	resolvedApp, appErr := resolveSecretApp(*app)
	if appErr != nil {
		return printErr("Could not resolve app", appErr)
	}
	appSource := targetValueSource(*app, resolvedApp)
	*app = resolvedApp
	if (!*interactive && len(positionals) < 1) || (*interactive && len(positionals) != 0) {
		PrintUsage(os.Stderr, "usage: gregale env unset [--app <slug>] (KEY...|--interactive) [--scope <name>] [--restart] [--dry-run] [--wait-for-ack [--timeout 2m]]", "secrets")
		return 1
	}
	if *plain {
		return unsetPlainVariables(fs, *app, *scope, positionals)
	}
	if *interactive {
		invalid := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name != "interactive" && f.Name != "app" && f.Name != "scope" {
				invalid = true
			}
		})
		if invalid {
			return printErr("Invalid interactive removal flags", fmt.Errorf("--interactive accepts --app and --scope; choose restart and acknowledgement options in the flow"))
		}
		return secretsUnsetInteractive(*app, *scope)
	}
	if *timeout <= 0 {
		fmt.Fprintln(os.Stderr, "secret unset: --timeout must be greater than zero")
		return 1
	}
	timeoutSpecified := false
	fs.Visit(func(value *flag.Flag) {
		if value.Name == "timeout" {
			timeoutSpecified = true
		}
	})
	if timeoutSpecified && !*waitForAck {
		fmt.Fprintln(os.Stderr, "secret unset: --timeout requires --wait-for-ack")
		return 1
	}
	resolvedScope, resolveErr := resolveEnvironmentFlagOrContext(*scope)
	if resolveErr != nil {
		return printErr("Could not read local project context", resolveErr)
	}
	scopeSource := targetValueSource(*scope, resolvedScope)
	*scope = resolvedScope
	keys := []string{}
	seen := map[string]bool{}
	for _, key := range positionals {
		if problem := api.ValidateSecretKey(key); problem != nil {
			return printErr("Invalid secret key", errors.New(problem.Detail))
		}
		if !seen[key] {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	if problem := api.ValidateScope(scopeOrDefault(*scope)); problem != nil {
		return printErr("Invalid scope", errors.New(problem.Detail))
	}
	if *dryRun {
		return previewSecrets("unset", *app, *scope, appSource, scopeSource, keys, "", *restart, *waitForAck, *timeout)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *noGuard {
		client = client.WithoutConfigGuard()
	}
	printMutationTarget(*app, *scope, appSource, scopeSource)
	if *purgeHistory {
		client = client.WithPurgeHistory()
	}
	if len(keys) > 1 {
		return executeSecretsUnsetBatch(client, *app, keys, *scope, *restart, *waitForAck, *timeout)
	}
	return executeSecretsUnset(context.Background(), client, *app, keys[0], *scope, *restart, *waitForAck, *timeout)
}

const parkedSecretChangeNote = "Nothing is running to restart (the app or this environment is parked); its next wake boots with the updated secrets, so no restart was needed."

// restartAfterSecretChange restarts an app so running instances pick up a
// secret change. The restart API refuses an app that is not active, and a
// parked app has no instance running the old environment: its next wake
// boots with the change. That case reports parked instead of failing the
// command after the secret was already written (hunt #9 H9-74: `secrets unset
// --restart` on a parked app removed the secret and exited 5).
//
// scope is the env scope the change was written to: only the deployment
// serving it restarts, so a staging change leaves production running.
func restartAfterSecretChange(ctx context.Context, client *Client, app, scope string) (wakeID string, parked bool, err error) {
	out, notRunning, err := client.RestartAppFreshInScope(ctx, app, scope)
	if err == nil {
		// Nothing of scope's deployment is running: like a parked app, its
		// next wake boots with the change.
		return out.WakeID, notRunning, nil
	}
	if info, getErr := client.GetApp(ctx, app); getErr == nil && info.Status == "evicted_cold" {
		return "", true, nil
	}
	return "", false, err
}

// secretRestartWait bounds how long `env set|unset --restart` follows the
// rolling refresh it requested before handing back a resume command.
const secretRestartWait = 5 * time.Minute

// waitSecretRestart follows an accepted fresh restart until the rolling
// refresh completes: fresh instances serve and the stale ones are withdrawn.
// Returning at acceptance let callers hit the app mid-refresh and read a 503
// (2026-11-15 production journey run). A refresh that is still running at
// the bound is not an error: it continues server-side, so the caller gets a
// warning and the status command instead.
func waitSecretRestart(ctx context.Context, client *Client, app, wakeID string) error {
	if wakeID == "" {
		return nil
	}
	waitCtx, cancel := context.WithTimeout(ctx, secretRestartWait)
	defer cancel()
	last, err := pollAppRestartStatus(waitCtx, client, app, wakeID, true, 2*time.Second, nil)
	if err == nil {
		return nil
	}
	if last.Status == "failed" {
		return err
	}
	if waitCtx.Err() != nil && ctx.Err() == nil {
		PrintWarn(osStderr, "Restart still in progress after %s (last status: %s); follow it with: %s", secretRestartWait, orUnknown(last.Status), restartStatusCommand(app, wakeID))
		return nil
	}
	return err
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func executeSecretsUnset(ctx context.Context, client *Client, app, key, scope string, restart, waitForAck bool, timeout time.Duration) int {
	revocation, err := unsetSecretWithStatus(ctx, client, app, key, scope)
	if err != nil {
		return printErr("Unset failed", err)
	}
	// Running instances keep the environment they booted with; like
	// `secrets set --restart`, a restart applies the removal now.
	wakeID := ""
	if restart {
		var parked bool
		wakeID, parked, err = restartAfterSecretChange(ctx, client, app, scope)
		if err != nil {
			return printConfigurationPartialError("Secret removed, but restart failed", err, app, scope, "Secret removal was saved; restart was not confirmed.", []string{key}, "")
		}
		if parked {
			// Nothing runs the old environment; skip the restart receipt.
			restart = false
			if !jsonOutput {
				PrintOK(osStdout, "%s", parkedSecretChangeNote)
			}
		} else if !waitForAck {
			if err := waitSecretRestart(ctx, client, app, wakeID); err != nil {
				return printConfigurationPartialError("Secret removed, but restart failed", err, app, scope, "Secret removal was saved; the restart did not complete.", []string{key}, "")
			}
		}
	}
	if jsonOutput {
		receipt := map[string]any{
			"app": app, "status": "deleted", "scope": scopeOrDefault(scope), "key": key,
			"deleted": true, "revocation_id": revocation.ID,
			"revocation_status":  revocation.Status,
			"target_count":       revocation.TargetCount,
			"acknowledged_count": revocation.AcknowledgedCount,
			"pending_count":      revocation.PendingCount,
		}
		if restart {
			receipt["restart_requested"] = true
			receipt["wake_id"] = wakeID
		}
		if waitForAck {
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			progress, err := waitForSecretRevocationAck(ctx, client, app, revocation.ID)
			if err != nil {
				return printConfigurationPartialError("Secret revocation acknowledgement incomplete", err, app, scope, "Secret removal was saved; runtime acknowledgement is incomplete.", []string{key}, wakeID)
			}
			receipt["revocation_status"] = progress.Status
			receipt["target_count"] = progress.TargetCount
			receipt["acknowledged_count"] = progress.AcknowledgedCount
			receipt["pending_count"] = progress.PendingCount
		}
		return jsonOut(writeJSON(receipt))
	}
	PrintOK(osStdout, "%s unset (scope=%s, revocation=%s)", key, scopeOrDefault(scope), revocation.ID)
	if restart {
		PrintOK(osStdout, "Restart requested after secret removal (wake_id=%s)", wakeID)
	} else {
		PrintWarn(osStdout, "Running instances keep the removed secret until their next cold wake. Use --restart to apply now.")
	}
	printSecretUpdateNextSteps(app, scope, wakeID, key)
	if waitForAck {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		progress, err := waitForSecretRevocationAck(ctx, client, app, revocation.ID)
		if err != nil {
			return printConfigurationPartialError("Secret revocation acknowledgement incomplete", err, app, scope, "Secret removal was saved; runtime acknowledgement is incomplete.", []string{key}, wakeID)
		}
		PrintOK(osStdout, "All %d authorized runtime(s) acknowledged secret removal", progress.AcknowledgedCount)
	}
	return 0
}

// scopeOrDefault returns "default" for empty scope, else scope
// itself. Used for human-facing messages (PrintOK / hint lines)
// where an empty scope would render as "" and confuse the
// customer — server-side, empty scope also collapses to "default"
// via cmd/apid/handlers_env.go::scopeFromQuery, so the two
// stay byte-equivalent.
func scopeOrDefault(scope string) string {
	if scope == "" {
		return "default"
	}
	return scope
}

// --- list-all (account-wide) ----------------------------------------------
//
// secretsListAll walks GET /v1/secrets (account-wide; per-app sealed
// envelopes). Operator compliance flow needs a flat row stream across
// every app — they cannot get this view without iterating apps
// themselves and stitching the per-app responses together.
//
// The wire shape carries ONLY the sealed ciphertext (no plaintext),
// so this leaf is safe for log + JSON output. Pagination via the
// (slug, key) cursor — same convention as /v1/invoices.
func secretsListAll(args []string) int {
	fs := newFlagSet("secrets list-all", flag.ContinueOnError)
	before := fs.String("before", "", "pagination cursor from a previous call's next_before (slug|key)")
	limit := fs.Int("limit", api.SecretsListPageMax, "page size (1..100; server caps at 100)")
	secretClass := fs.String("class", "", "filter this page by class (persistent, ephemeral or build)")
	olderThan := fs.String("older-than", "", "filter this page to secrets not updated within a duration (for example 90d or 2160h)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if !validSecretClass(*secretClass) {
		return printErr("Invalid --class", fmt.Errorf("must be %s; got %q", secretClassChoices, *secretClass))
	}
	age, err := parseSecretAge(*olderThan)
	if err != nil {
		return printErr("Invalid --older-than", err)
	}
	if *limit < 1 || *limit > api.SecretsListPageMax {
		return printErr("Invalid --limit", fmt.Errorf("must be in [1,%d]; got %d", api.SecretsListPageMax, *limit))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetSecrets(context.Background(), *before, *limit)
	if err != nil {
		return printErr("List-all failed", err)
	}
	if *secretClass != "" {
		filtered := resp.Secrets[:0]
		for _, secret := range resp.Secrets {
			if secretClassLabel(secret.SecretClass) == *secretClass {
				filtered = append(filtered, secret)
			}
		}
		resp.Secrets = filtered
	}
	if age > 0 {
		filterAccountSecretListByAge(&resp, time.Now().Add(-age))
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	if len(resp.Secrets) == 0 {
		if *secretClass != "" && age > 0 {
			_, _ = fmt.Fprintf(osStdout, "(no %s secrets older than %s on this page)\n", *secretClass, *olderThan)
		} else if *secretClass != "" {
			_, _ = fmt.Fprintf(osStdout, "(no %s secrets on this page)\n", *secretClass)
		} else if age > 0 {
			_, _ = fmt.Fprintf(osStdout, "(no secrets older than %s on this page)\n", *olderThan)
		} else {
			_, _ = fmt.Fprintln(osStdout, "(no secrets)")
		}
		if resp.NextBefore != "" {
			_, _ = fmt.Fprintf(osStderr, "next page: --before %s\n", resp.NextBefore)
		}
		return 0
	}
	for _, s := range resp.Secrets {
		_, _ = fmt.Fprintf(osStdout, "%-32s %-32s %-10s %s\n", s.AppSlug, s.Key, secretClassLabel(s.SecretClass), s.UpdatedAt)
	}
	if resp.NextBefore != "" {
		_, _ = fmt.Fprintf(osStderr, "next page: --before %s\n", resp.NextBefore)
	}
	return 0
}

type secretAuditFinding struct {
	AppSlug   string `json:"app_slug"`
	Scope     string `json:"scope"`
	Key       string `json:"key"`
	Class     string `json:"secret_class"`
	UpdatedAt string `json:"updated_at"`
	// ValueChangedAt is when the value last changed (ADR-20261205144951);
	// the age counts from it when the server sends it.
	ValueChangedAt string `json:"value_changed_at,omitempty"`
	Age            string `json:"age"`
}

type secretAuditReport struct {
	AuditedAt             string               `json:"audited_at"`
	OlderThan             string               `json:"older_than"`
	Scanned               int                  `json:"scanned"`
	UnknownUpdatedAtCount int                  `json:"unknown_updated_at_count"`
	StaleCount            int                  `json:"stale_count"`
	StaleSecrets          []secretAuditFinding `json:"stale_secrets"`
	// ManagedSkipped counts credentials the platform rotates (managed
	// Postgres, object storage), which the audit leaves out.
	ManagedSkipped int `json:"managed_skipped,omitempty"`
}

func secretsAudit(args []string) int {
	fs := newFlagSet("secrets audit", flag.ContinueOnError)
	olderThan := fs.String("older-than", "", "required age threshold (for example 90d or 2160h)")
	failOnStale := fs.Bool("fail-on-stale", false, "exit non-zero when any secret exceeds the age threshold")
	org := fs.String("org", "", "without --older-than: report an organization's keys")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *olderThan == "" {
		return secretsRotationAudit(*org, *failOnStale)
	}
	if *org != "" {
		return printErr("Invalid --org", fmt.Errorf("--org applies to the rotation policy audit (without --older-than)"))
	}
	age, err := parseSecretAge(*olderThan)
	if err != nil {
		return printErr("Invalid --older-than", err)
	}
	if age == 0 {
		return printErr("Invalid --older-than", fmt.Errorf("required; provide a positive duration such as 90d"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	report, err := collectSecretAudit(context.Background(), client, age, time.Now().UTC())
	if err != nil {
		return printErr("Audit failed", err)
	}
	report.OlderThan = *olderThan
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		renderSecretAudit(osStdout, report)
	}
	if *failOnStale && report.StaleCount > 0 {
		return printErr("Stale secrets found", fmt.Errorf("%d secret(s) have not been updated within %s", report.StaleCount, *olderThan))
	}
	return 0
}

func collectSecretAudit(ctx context.Context, client *api.Client, age time.Duration, now time.Time) (secretAuditReport, error) {
	report := secretAuditReport{AuditedAt: now.Format(time.RFC3339Nano), StaleSecrets: make([]secretAuditFinding, 0)}
	cutoff := now.Add(-age)
	seenCursors := make(map[string]struct{})
	before := ""
	for {
		page, err := client.GetSecrets(ctx, before, api.SecretsListPageMax)
		if err != nil {
			return secretAuditReport{}, err
		}
		report.Scanned += len(page.Secrets)
		for _, secret := range page.Secrets {
			if secret.Managed {
				report.ManagedSkipped++
				continue
			}
			changedAt := secret.ValueChangedAt
			if changedAt == "" {
				changedAt = secret.UpdatedAt
			}
			updated, ok := parseSecretUpdatedAt(changedAt)
			if !ok {
				report.UnknownUpdatedAtCount++
				continue
			}
			if updated.After(cutoff) {
				continue
			}
			secretAge := now.Sub(updated)
			report.StaleSecrets = append(report.StaleSecrets, secretAuditFinding{
				AppSlug: secret.AppSlug, Scope: scopeOrDefault(secret.Scope), Key: secret.Key,
				Class: secretClassLabel(secret.SecretClass), UpdatedAt: secret.UpdatedAt, ValueChangedAt: secret.ValueChangedAt,
				Age: secretAge.Round(time.Second).String(),
			})
		}
		if page.NextBefore == "" {
			break
		}
		if _, exists := seenCursors[page.NextBefore]; exists {
			return secretAuditReport{}, fmt.Errorf("account secret pagination repeated a cursor")
		}
		seenCursors[page.NextBefore] = struct{}{}
		before = page.NextBefore
	}
	report.StaleCount = len(report.StaleSecrets)
	return report, nil
}

func renderSecretAudit(w io.Writer, report secretAuditReport) {
	defer func() {
		if report.ManagedSkipped > 0 {
			_, _ = fmt.Fprintf(w, "%d platform-managed credential(s) skipped: Gregale rotates those.\n", report.ManagedSkipped)
		}
	}()
	if report.StaleCount == 0 {
		_, _ = fmt.Fprintf(w, "No known timestamps exceed %s (scanned %d; %d unknown updated_at value(s) not classified).\n", report.OlderThan, report.Scanned, report.UnknownUpdatedAtCount)
		return
	}
	_, _ = fmt.Fprintf(w, "%d secret(s) have remained unchanged in Gregale for at least %s (scanned %d; %d unknown updated_at value(s) not classified):\n", report.StaleCount, report.OlderThan, report.Scanned, report.UnknownUpdatedAtCount)
	for _, finding := range report.StaleSecrets {
		_, _ = fmt.Fprintf(w, "  %s/%s/%s · %s · age %s · updated %s\n", finding.AppSlug, finding.Scope, finding.Key, finding.Class, finding.Age, finding.UpdatedAt)
	}
}
