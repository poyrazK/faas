// adr: 20270101182500 — `gregale insight import ...`.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/flags"
)

const insightImportVerbs = "create|list|delete"

// insightImportRetries is how often a batch is sent again after a transient
// failure, first after insightImportRetryWait and then twice as long.
const insightImportRetries = 6

var insightImportRetryWait = time.Second

type insightImportFlags struct {
	project, environment, format, customer, value, from, until, zone *string
	dryRun                                                           *bool
	events, maps, properties                                         repeatedFlag
}

// insightImportReceipt is `insight import create --json`. Import is absent
// for a dry run.
type insightImportReceipt struct {
	Import    *api.InsightImport         `json:"import,omitempty"`
	Scan      insightImportScan          `json:"scan"`
	Allowance api.InsightImportAllowance `json:"allowance"`
	DryRun    bool                       `json:"dry_run"`
}

func cmdInsightImport(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "gregale "+cliTreeSpellPath("insights imports")+" "+insightImportVerbs, "insights")
		return 1
	}
	switch verb, args := args[0], args[1:]; verb {
	case "create":
		return cmdInsightImportCreate(args)
	case "list", "delete":
		return cmdInsightImportManage(verb, args)
	default:
		printCommandValidation(os.Stderr, "gregale insight import: unknown subcommand %q (%s)\n", verb, insightImportVerbs)
		return 1
	}
}

func cmdInsightImportCreate(args []string) int {
	fs := newFlagSet("insights-imports-create", flag.ContinueOnError)
	f := insightImportFlags{
		project:     fs.String("project", "", "project slug"),
		environment: fs.String("environment", "production", "named project environment"),
		format:      fs.String("format", "", "posthog, mixpanel, gregale or csv (default: detected)"),
		customer:    fs.String("customer-property", "", "property that holds the customer's external reference"),
		value:       fs.String("value-property", "", "property whose whole number becomes the event's value"),
		from:        fs.String("from", "", "import events from this RFC 3339 time or duration ago"),
		until:       fs.String("until", "", "import events before this RFC 3339 time or duration ago"),
		zone:        fs.String("time-zone", "UTC", "time zone of times that do not name one"),
		dryRun:      fs.Bool("dry-run", false, "show what would be imported and stop"),
	}
	fs.Var(&f.events, "event", "import only this event, by its name in the file (repeatable)")
	fs.Var(&f.maps, "map", "import event SOURCE as NAME, as SOURCE=NAME (repeatable)")
	fs.Var(&f.properties, "property", "keep this property, as SOURCE or SOURCE=KEY (repeatable)")
	paths, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	defaultLinkedProject(f.project)
	if *f.project == "" || len(paths) == 0 {
		PrintUsage(os.Stderr, needsProjectUsage(cliTreeSpellPath("insights imports create"), *f.project, " and a FILE"), "insights")
		return 1
	}
	now := time.Now().UTC()
	source, from, until, err := f.source(paths, now)
	if err != nil {
		printCommandValidation(os.Stderr, "gregale %s: %v\n", cliTreeSpellPath("insights imports create"), err)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	return runInsightImport(context.Background(), client, f, source, from, until, now)
}

// source checks the flags and returns the files with the rules they are read
// by. from and until are nil when the flags leave them open.
func (f insightImportFlags) source(paths []string, now time.Time) (*insightImportSource, *time.Time, *time.Time, error) {
	rules := insightImportRules{Version: 1, Format: *f.format, Events: f.events, Names: map[string]string{}, Properties: map[string]string{},
		CustomerProperty: *f.customer, ValueProperty: *f.value, From: *f.from, Until: *f.until, TimeZone: *f.zone}
	switch rules.Format {
	case "", insightImportPostHog, insightImportMixpanel, insightImportGregale, insightImportCSV:
	default:
		return nil, nil, nil, fmt.Errorf("--format is posthog, mixpanel, gregale or csv, not %q", rules.Format)
	}
	for source, name := range insightImportDefaultNames {
		rules.Names[source] = name
	}
	for _, raw := range f.maps {
		source, name, ok := cutLast(raw, "=")
		if !ok || source == "" || !flags.ValidEventName(name) || strings.HasPrefix(name, api.AnalyticsPlatformEventPrefix) {
			return nil, nil, nil, fmt.Errorf("--map %q is not SOURCE=NAME; NAME starts with a lowercase letter, then up to 63 of a-z 0-9 _ . -", raw)
		}
		rules.Names[source] = name
	}
	for _, raw := range f.properties {
		source, key, ok := cutLast(raw, "=")
		if !ok {
			source, key = raw, insightImportKeyName(raw)
		}
		if source == "" || !insights.ValidPropertyKey(key) {
			return nil, nil, nil, fmt.Errorf("--property %q is not SOURCE or SOURCE=KEY; KEY starts with a lowercase letter, then up to 63 of a-z 0-9 _", raw)
		}
		rules.Properties[source] = key
	}
	zone, err := time.LoadLocation(rules.TimeZone)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("--time-zone: %w", err)
	}
	from, err := insightsTime(*f.from, now)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("--from: %w", err)
	}
	until, err := insightsTime(*f.until, now)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("--until: %w", err)
	}
	return &insightImportSource{paths: paths, rules: rules, zone: zone}, from, until, nil
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

func runInsightImport(ctx context.Context, client *Client, f insightImportFlags, source *insightImportSource, from, until *time.Time, now time.Time) int {
	list, err := client.ListProjectInsightImports(ctx, *f.project, *f.environment)
	if err != nil {
		return printErr("Import not started", err)
	}
	start, end := list.Earliest, now
	if from != nil && from.After(start) {
		start = *from
	}
	if until != nil && until.Before(end) {
		end = *until
	}
	scan, digests, err := source.read(start, end, nil)
	if err != nil {
		return printErr("Import not started", err)
	}
	fingerprint, err := source.identify(digests)
	if err != nil {
		return printErr("Import not started", err)
	}
	receipt := insightImportReceipt{Scan: scan, Allowance: list.Allowance, DryRun: *f.dryRun}
	if !jsonOutput {
		printInsightImportScan(receipt, start, end, until == nil)
		printInsightImportReports(f, scan)
	}
	if err := checkInsightImport(scan, list.Names); err != nil {
		return printErr("Import not started", err)
	}
	if *f.dryRun {
		if jsonOutput {
			return jsonOut(writeJSON(receipt))
		}
		_, _ = fmt.Fprintln(osStdout, "\nDry run: nothing was imported.")
		return 0
	}
	req := api.StartInsightImportRequest{Fingerprint: fingerprint, Settings: source.rules.digest(), Name: insightImportLabel(source.paths), From: from, Until: until}
	imp, err := client.StartProjectInsightImport(ctx, *f.project, *f.environment, req)
	if err != nil {
		return printErr("Import not started", err)
	}
	if imp.Status == "complete" {
		return printInsightImported(receipt, imp, true)
	}
	if err := insightImportFits(ctx, client, f, imp, receipt); err != nil {
		return printErr("Import not started", err)
	}
	if imp, err = sendInsightImport(ctx, client, f, source, imp, scan.Total); err != nil {
		code := printErr("Import stopped", err)
		insightSetupNote("%d events are in. Run the same command again to go on, or undo it: gregale insight import delete %s --project %s%s",
			imp.Accepted, imp.ID, *f.project, insightEnvironmentArg(*f.environment))
		return code
	}
	return printInsightImported(receipt, imp, false)
}

// checkInsightImport refuses an import that would leave data behind: held are
// the names and property keys the environment already has.
func checkInsightImport(scan insightImportScan, held api.InsightImportNames) error {
	if scan.Total == 0 {
		return errors.New("the files hold no event to import")
	}
	names := make([]string, 0, len(scan.Events))
	for _, e := range scan.Events {
		names = append(names, e.Name)
	}
	if n, left := insightImportRoom(names, held.Events, held.EventsMax); n > left {
		return fmt.Errorf("the files hold %d event names that are new to this environment, which has room for %d more from imports; pick the ones you need with --event", n, left)
	}
	if n, left := insightImportRoom(scan.Properties, held.Properties, held.PropertiesMax); n > left {
		return fmt.Errorf("the events hold %d properties that are new to this environment, which has room for %d more from imports; pick the ones you need with --property", n, left)
	}
	return nil
}

// insightImportRoom is how many of names are not held yet, and how many more
// an import may add.
func insightImportRoom(names, held []string, limit int) (added, left int) {
	known := map[string]bool{}
	for _, name := range held {
		known[name] = true
	}
	for _, name := range names {
		if !known[name] {
			known[name] = true
			added++
		}
	}
	return added, max(limit-len(held), 0)
}

// insightImportFits refuses an import the month's allowance cannot hold, and
// takes back one that has not stored anything yet.
func insightImportFits(ctx context.Context, client *Client, f insightImportFlags, imp api.InsightImport, receipt insightImportReceipt) error {
	rest := receipt.Scan.Total - imp.Accepted - imp.Dropped
	left := max(receipt.Allowance.Limit-receipt.Allowance.Used, 0)
	if rest <= left {
		return nil
	}
	if imp.NextBatch == 0 {
		if _, err := client.DeleteProjectInsightImport(ctx, *f.project, *f.environment, imp.ID); err != nil {
			return err
		}
	} else {
		return fmt.Errorf("the %d events still to come do not fit: %d of this month's %d imported events are left; run the same command again after the 1st (UTC), or undo the import: gregale insight import delete %s --project %s%s",
			rest, left, receipt.Allowance.Limit, imp.ID, *f.project, insightEnvironmentArg(*f.environment))
	}
	return fmt.Errorf("%d events do not fit: %d of this month's %d imported events are left; start later with --from, or pick events with --event", rest, left, receipt.Allowance.Limit)
}

// sendInsightImport sends the batches the import does not hold yet.
func sendInsightImport(ctx context.Context, client *Client, f insightImportFlags, source *insightImportSource, imp api.InsightImport, total int64) (api.InsightImport, error) {
	next, sent := int64(0), int64(0)
	progress := !jsonOutput && term.IsTerminal(int(os.Stderr.Fd()))
	batches := insightImportBatches{send: func(events []api.InsightImportEvent, identities []api.InsightImportIdentity, last bool) error {
		batch := next
		next, sent = next+1, sent+int64(len(events))
		if batch < imp.NextBatch {
			return nil
		}
		res, err := addInsightImportBatch(ctx, client, f, imp.ID, api.InsightImportBatchRequest{Batch: batch, Events: events, Identities: identities, Last: last})
		if err != nil {
			return err
		}
		imp = res.Import
		if progress {
			_, _ = fmt.Fprintf(osStderr, "\rImported %d of %d", sent, total)
			if last {
				_, _ = fmt.Fprintln(osStderr)
			}
		}
		return nil
	}}
	if _, _, err := source.read(imp.From, imp.Until, &batches); err != nil {
		return imp, err
	}
	return imp, batches.finish()
}

// addInsightImportBatch repeats a batch after a transient failure; the import
// counts a batch once.
func addInsightImportBatch(ctx context.Context, client *Client, f insightImportFlags, id string, req api.InsightImportBatchRequest) (api.InsightImportBatchResult, error) {
	wait := insightImportRetryWait
	for attempt := 0; ; attempt++ {
		res, err := client.AddProjectInsightImportBatch(ctx, *f.project, *f.environment, id, req)
		if err == nil || attempt == insightImportRetries || !api.TransientReadError(err) {
			return res, err
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(wait):
		}
		wait *= 2
	}
}

func printInsightImportScan(r insightImportReceipt, from, until time.Time, openEnd bool) {
	s := r.Scan
	_, _ = fmt.Fprintf(osStdout, "%d %s events from %s to %s:\n", s.Total, s.Format, from.Format(time.RFC3339), until.Format(time.RFC3339))
	w := tabwriter.NewWriter(osStdout, 0, 2, 2, ' ', 0)
	for i, e := range s.Events {
		if i == 20 {
			_, _ = fmt.Fprintf(w, "  and %d more\n", len(s.Events)-i)
			break
		}
		_, _ = fmt.Fprintf(w, "  %s\t%d", e.Name, e.Events)
		if e.Source != e.Name {
			_, _ = fmt.Fprintf(w, "\twas %q", terminalSafe(e.Source))
		}
		_, _ = fmt.Fprintln(w)
	}
	_ = w.Flush()
	for _, skip := range []struct {
		n   int64
		why string
	}{
		{s.Skipped.OutOfRange, "outside the time range"}, {s.Skipped.ToolEvents, "the tool's own events; import one with --map '$name=new_name'"},
		{s.Skipped.NotSelected, "not named with --event"}, {s.Skipped.Duplicates, "exported twice"}, {s.Skipped.BadTime, "without a readable time"},
		{s.Skipped.BadName, "with a name that has no letters; name them with --map"}, {s.Skipped.NobodyToName, "without a user"},
	} {
		if skip.n > 0 {
			_, _ = fmt.Fprintf(osStdout, "Left out: %d %s\n", skip.n, skip.why)
		}
	}
	if s.ValuesSkipped > 0 {
		_, _ = fmt.Fprintf(osStdout, "%d events have a value that is not a whole number; they are imported without it\n", s.ValuesSkipped)
	}
	if n := len(s.PropertiesLeftOff); n > 0 {
		shown := strings.Join(s.PropertiesLeftOff[:min(n, 10)], ", ")
		if n > 10 {
			shown += fmt.Sprintf(" and %d more", n-10)
		}
		_, _ = fmt.Fprintf(osStdout, "Left out: columns %s; an event holds %d, so choose them with --property\n", terminalSafe(shown), api.AnalyticsEventMaxProperties)
	}
	if s.Identities > 0 {
		_, _ = fmt.Fprintf(osStdout, "Sign-ins: %d anonymous identifiers are linked to their users\n", s.Identities)
	}
	_, _ = fmt.Fprintf(osStdout, "Import allowance this month: %d of %d used\n", r.Allowance.Used, r.Allowance.Limit)
	if openEnd {
		_, _ = fmt.Fprintln(osStdout, "If this environment already gets live events, add --until with the time they started, or those days count twice.")
	}
}

// printInsightImportReports says how to read events that name no customer:
// reports count customers unless told otherwise.
func printInsightImportReports(f insightImportFlags, s insightImportScan) {
	if len(s.Events) == 0 {
		return
	}
	example := fmt.Sprintf("gregale insight event list %s --unit subject --project %s%s", s.Events[0].Name, *f.project, insightEnvironmentArg(*f.environment))
	switch {
	case s.WithoutCustomer > 0:
		_, _ = fmt.Fprintf(osStdout, "%d events name no customer, so they show only in reports by user: %s\n", s.WithoutCustomer, example)
		if *f.customer == "" {
			_, _ = fmt.Fprintln(osStdout, "To count them per customer, name the property that holds the customer's external reference with --customer-property.")
		}
	default:
		_, _ = fmt.Fprintf(osStdout, "Events of a customer this account does not have show only in reports by user: %s\n", example)
	}
}

func printInsightImported(receipt insightImportReceipt, imp api.InsightImport, before bool) int {
	receipt.Import = &imp
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	if before {
		_, _ = fmt.Fprintf(osStdout, "\nThese files were already imported (%s): %d events. Nothing was added.\n", imp.ID, imp.Accepted)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "\nImported %d events (%s)\n", imp.Accepted, imp.ID)
	if imp.Dropped > 0 {
		_, _ = fmt.Fprintf(osStdout, "%d events were refused: past the event name limit, without a known customer or user, or too old by now\n", imp.Dropped)
	}
	return 0
}

func cmdInsightImportManage(verb string, args []string) int {
	fs := newFlagSet("insights-imports-"+verb, flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	environment := fs.String("environment", "production", "named project environment")
	positionals, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	want, needs := 0, ""
	if verb == "delete" {
		want, needs = 1, " and an import ID"
	}
	defaultLinkedProject(project)
	if *project == "" || len(positionals) != want {
		PrintUsage(os.Stderr, needsProjectUsage(cliTreeSpellPath("insights imports "+verb), *project, needs), "insights")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if verb == "list" {
		out, err := client.ListProjectInsightImports(context.Background(), *project, *environment)
		return insightsOut(out, err, func() { printInsightImports(out) })
	}
	return deleteInsightImport(context.Background(), client, *project, *environment, positionals[0])
}

func deleteInsightImport(ctx context.Context, client *Client, project, environment, id string) int {
	var deleted int64
	for {
		step, err := client.DeleteProjectInsightImport(ctx, project, environment, id)
		if err != nil {
			code := printErr("Import not deleted", err)
			if deleted > 0 {
				insightSetupNote("%d of its events are gone. Run the same command again to delete the rest.", deleted)
			}
			return code
		}
		if deleted += step.Deleted; step.Done {
			break
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"id": id, "deleted_events": deleted}))
	}
	_, _ = fmt.Fprintf(osStdout, "Deleted import %s and its %d events\n", id, deleted)
	return 0
}

func printInsightImports(out api.InsightImportList) {
	_, _ = fmt.Fprintf(osStdout, "Import allowance this month: %d of %d used\n", out.Allowance.Used, out.Allowance.Limit)
	if len(out.Imports) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No imports. Start one: gregale insight import create FILE")
		return
	}
	w := tabwriter.NewWriter(osStdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tFILES\tSTATUS\tEVENTS\tFROM\tUNTIL")
	for _, i := range out.Imports {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n", i.ID, terminalSafe(i.Name), i.Status, i.Accepted, i.From.Format(time.DateOnly), i.Until.Format(time.DateOnly))
	}
	_ = w.Flush()
}
