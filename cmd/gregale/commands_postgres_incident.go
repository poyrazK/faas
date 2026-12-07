package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func cmdPostgresIncident(args []string) int {
	fs := newFlagSet("postgres incident", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	scope := fs.String("scope", "", "exact app binding scope (defaults to the linked environment or default)")
	since := fs.String("since", "", "lookback such as 30m or 2h (default 30m)")
	promotion := fs.String("promotion", "", "compare query statistics around a verified promotion UUID or latest")
	livePressure := fs.Bool("live-pressure", false, "sample connections and lock waits from the running native primary")
	lockDetails := fs.Bool("lock-details", false, "show sampled waiters grouped by blocker and include live pressure")
	watch := fs.Bool("watch", false, "watch changes in live lock waits and blocker chains")
	interval := fs.Duration("interval", postgresIncidentWatchDefaultInterval, "watch poll interval from 1s to 1m")
	timeout := fs.Duration("timeout", postgresIncidentWatchDefaultTimeout, "watch duration up to 30m")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	ref := strings.TrimSpace(fs.Arg(0))
	if fs.NArg() != 1 || ref == "" {
		PrintUsage(os.Stderr, "usage: gregale postgres incident get DATABASE [--app SLUG] [--scope SCOPE] [--since DURATION] [--promotion ID|latest] [--live-pressure] [--lock-details] [--watch [--interval DURATION] [--timeout DURATION]] [--json]", "postgres")
		return 1
	}
	watchOptions := postgresIncidentWatchOptions{interval: *interval, timeout: *timeout}
	if err := validatePostgresIncidentWatch(fs, *watch, watchOptions); err != nil {
		return printErr("Invalid incident watch options", err)
	}
	var promotionID string
	if flagWasSet(fs, "promotion") {
		var err error
		promotionID, err = postgresdiagnosis.PromotionSelector(*promotion)
		if err != nil {
			return printErr("Invalid --promotion value", err)
		}
	}
	lookback, err := postgresdiagnosis.IncidentLookback(*since)
	if err != nil {
		return printErr("Invalid incident period", err)
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil {
		return printErr("Could not select an app", err)
	}
	if !api.ValidAppSlug(slug) && !api.IsPreviewAppSlug(slug) {
		return printErr("Invalid app", api.ErrValidation("--app must name an app by its slug"))
	}
	selectedScope, err := resolveEnvironmentFlagOrContext(*scope)
	if err != nil {
		return printErr("Could not select a scope", err)
	}
	selectedScope = postgresdiagnosis.Scope(selectedScope)
	if problem := api.ValidateScope(selectedScope); problem != nil {
		return printErr("Invalid scope", problem)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *watch {
		return cmdPostgresIncidentWatch(client, slug, selectedScope, ref, watchOptions)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	target, err := resolveBoundPostgresTarget(ctx, client, slug, selectedScope, ref)
	if err != nil {
		return printErr("Could not select the incident target", err)
	}
	report := postgresdiagnosis.ReadIncidentWithOptions(ctx, client, target, lookback, postgresdiagnosis.IncidentReadOptions{
		AllowDependencies: true, LivePressure: *livePressure, LockDetails: *lockDetails,
	})
	if promotionID != "" {
		report.PromotionQueries = postgresdiagnosis.ReadPromotionQueryImpact(ctx, client, target, promotionID, report.CheckedAt)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	renderPostgresIncident(osStdout, report)
	return 0
}

func resolveBoundPostgresTarget(ctx context.Context, client *Client, slug, scope, ref string) (postgresdiagnosis.IncidentTarget, error) {
	app, err := client.GetApp(ctx, slug)
	if err != nil {
		return postgresdiagnosis.IncidentTarget{}, err
	}
	if app.ID == "" || app.Slug != slug {
		return postgresdiagnosis.IncidentTarget{}, fmt.Errorf("app metadata did not identify %q", slug)
	}
	org := client.ProjectOrganization()
	id, err := postgresDatabaseIDInOrganization(ctx, client, org, ref)
	if err != nil {
		return postgresdiagnosis.IncidentTarget{}, err
	}
	bindings, err := readPostgresBindingList(ctx, client, org, id)
	if err != nil {
		return postgresdiagnosis.IncidentTarget{}, fmt.Errorf("confirm app binding: %w", err)
	}
	if !slices.ContainsFunc(bindings.Items, func(b api.ManagedPostgresBinding) bool {
		return b.AppID == app.ID && b.DatabaseID == id && postgresdiagnosis.Scope(b.Scope) == scope && b.State != "deleted"
	}) {
		return postgresdiagnosis.IncidentTarget{}, api.ErrValidation("the database is not bound to the selected app and scope")
	}
	return postgresdiagnosis.IncidentTarget{App: slug, AppID: app.ID, Scope: scope, ProjectID: app.ProjectID, Organization: org, DatabaseID: id}, nil
}

func renderPostgresIncident(w io.Writer, r postgresdiagnosis.IncidentReport) {
	_, _ = fmt.Fprintf(w, "PostgreSQL incident for %s, app %s, scope %s\n", r.Database, r.App, r.Scope)
	_, _ = fmt.Fprintf(w, "  %s (%s) · %s\n", r.Status, r.Code, r.Detail)
	_, _ = fmt.Fprintf(w, "  Requested lookback from %s\n", r.Since.Format(time.RFC3339))
	_, _ = fmt.Fprintf(w, "  Serving release evidence: %s (%s)\n", r.Release.Status, r.Release.Code)
	for _, id := range r.Release.ServingDeploymentIDs {
		_, _ = fmt.Fprintf(w, "    %s\n", id)
	}
	_, _ = fmt.Fprintf(w, "  Provider health: %s (%s)\n", r.Health.Status, r.Health.Code)
	if r.Health.ObservedAt != nil {
		_, _ = fmt.Fprintf(w, "    %s, compute %s, sampled %s\n", r.Health.ProviderHealth, r.Health.ComputeState, r.Health.ObservedAt.Format(time.RFC3339))
	}
	_, _ = fmt.Fprintf(w, "  Recorded wakes: %s (%s)\n", r.Activity.Status, r.Activity.Code)
	if r.Activity.Starts != nil {
		_, _ = fmt.Fprintf(w, "    %d starts across the database\n", *r.Activity.Starts)
	}
	for _, started := range r.Activity.RecentStarts {
		_, _ = fmt.Fprintf(w, "    %s\n", started.Format(time.RFC3339))
	}
	_, _ = fmt.Fprintf(w, "  App-wide PostgreSQL spans: %s (%s)\n", r.Dependencies.Status, r.Dependencies.Code)
	for _, group := range r.Dependencies.Groups {
		_, _ = fmt.Fprintf(w, "    %d represented calls, %d errors, p95 %d ms\n", group.Calls, group.ErrorCalls, group.P95MS)
	}
	renderIncidentConnectionBudget(w, r.ConnectionBudget, r.NextAction)
	nextAction := strings.ReplaceAll(r.NextAction, "_", " ")
	if pressure := r.LivePressure; pressure != nil {
		_, _ = fmt.Fprintf(w, "  Live pressure: %s (%s)\n", pressure.Status, pressure.Code)
		if pressure.SampledAt != nil && pressure.Connections != nil && pressure.Transactions != nil {
			_, _ = fmt.Fprintf(w, "    Sampled at %s\n", formatBackupTimestamp(*pressure.SampledAt))
			_, _ = fmt.Fprintf(w, "    Primary connections: %d / %d ordinary slots\n", pressure.Connections.InUse, pressure.Connections.Limit)
			_, _ = fmt.Fprintf(w, "    Database lock waiters: %d\n", pressure.Transactions.LockWaits)
			age := int64(0)
			if pressure.Transactions.OldestIdleTransactionMS != nil {
				age = *pressure.Transactions.OldestIdleTransactionMS
			}
			_, _ = fmt.Fprint(w, "    ")
			writePostgresTransactionAge(w, "Database sessions idle in transaction", pressure.Transactions.IdleInTransaction, age)
		}
		if locks := pressure.LockDetails; locks != nil {
			renderIncidentLockDetails(w, *locks)
		}
		if finding := pressure.LockFinding; finding != nil {
			if r.Code == finding.Code {
				nextAction = finding.NextActionDetail
			} else {
				_, _ = fmt.Fprintf(w, "    Lock finding (%s) · %s\n", finding.Code, finding.Detail)
				_, _ = fmt.Fprintf(w, "    Lock follow-up · %s\n", finding.NextActionDetail)
			}
		}
	}
	if impact := r.PromotionQueries; impact != nil {
		renderIncidentPromotionQueries(w, *impact)
	}
	_, _ = fmt.Fprintf(w, "  Next action: %s\n", nextAction)
}

func renderIncidentLockDetails(w io.Writer, locks postgresdiagnosis.IncidentLockDetails) {
	coverage := ""
	if locks.Truncated {
		coverage = " (partial)"
	}
	_, _ = fmt.Fprintf(w, "    Lock details: %d of %d waiters sampled%s\n", locks.SampledWaiters, locks.TotalWaiters, coverage)
	applicationNames := make(map[int32]string)
	for _, blocker := range locks.Blockers {
		_, _ = fmt.Fprintf(w, "      Blocker PID %d, waiting PIDs %v", blocker.PID, blocker.WaiterPIDs)
		if session := blocker.Session; session.Status == "observed" {
			_, _ = fmt.Fprint(w, " · ", session.State)
			if session.TransactionAgeMS != nil {
				_, _ = fmt.Fprintf(w, ", transaction age %s", time.Duration(*session.TransactionAgeMS)*time.Millisecond)
			}
			if session.ApplicationName != "" {
				applicationNames[blocker.PID] = session.ApplicationName
				_, _ = fmt.Fprintf(w, ", reported application %s", sessionField(session.ApplicationName))
			}
			wait := session.WaitEvent
			if wait == "" {
				wait = session.WaitEventType
			} else if session.WaitEventType != "" {
				wait = session.WaitEventType + "/" + wait
			}
			if wait != "" {
				_, _ = fmt.Fprintf(w, ", wait event %s", sessionField(wait))
			} else if session.WaitingOnLock != nil && *session.WaitingOnLock {
				_, _ = fmt.Fprint(w, ", also waiting on a lock")
			}
		} else {
			_, _ = fmt.Fprint(w, " · session details unavailable")
		}
		_, _ = fmt.Fprintln(w)
	}
	if len(locks.PreparedTransactionWaiterPIDs) > 0 {
		_, _ = fmt.Fprintf(w, "      Prepared transactions, waiting PIDs %v\n", locks.PreparedTransactionWaiterPIDs)
	}
	if len(locks.WaiterPIDsWithoutKnownBlockers) > 0 {
		_, _ = fmt.Fprintf(w, "      No blocker identified for waiting PIDs %v\n", locks.WaiterPIDsWithoutKnownBlockers)
	}
	if locks.BlockerLimitReached {
		_, _ = fmt.Fprintln(w, "      The sample reached the per-waiter blocker limit.")
	}
	for _, root := range locks.RootBlockers {
		path := make([]string, 0, len(root.ExampleChain))
		for _, pid := range root.ExampleChain {
			path = append(path, strconv.FormatInt(int64(pid), 10))
		}
		_, _ = fmt.Fprintf(w, "      Root blocker PID %d, sampled waiters %d", root.PID, len(root.WaiterPIDs))
		if name := applicationNames[root.PID]; name != "" {
			_, _ = fmt.Fprintf(w, " · reported application %s", sessionField(name))
		}
		_, _ = fmt.Fprintln(w)
		_, _ = fmt.Fprintf(w, "        Example chain %s\n", strings.Join(path, " → "))
	}
	for _, waiter := range locks.UnresolvedWaiters {
		_, _ = fmt.Fprintf(w, "      Unresolved chain for waiting PID %d (%s)\n", waiter.WaiterPID,
			strings.ReplaceAll(strings.Join(waiter.Reasons, ", "), "_", " "))
	}
}

func renderIncidentPromotionQueries(w io.Writer, impact postgresdiagnosis.PromotionQueryImpact) {
	if impact.PromotionID == "" {
		_, _ = fmt.Fprintf(w, "  Database-wide query impact: %s (%s)\n", impact.Status, impact.Code)
	} else {
		_, _ = fmt.Fprintf(w, "  Database-wide query impact for promotion %s: %s (%s)\n", impact.PromotionID, impact.Status, impact.Code)
	}
	if impact.CutoverAt != nil {
		_, _ = fmt.Fprintf(w, "    Cutover recorded at %s\n", impact.CutoverAt.Format(time.RFC3339Nano))
	}
	if capture := impact.Capture; capture != nil {
		if capture.CapturedAt != nil {
			_, _ = fmt.Fprintf(w, "    Historical evidence captured %s, retained until %s\n",
				capture.CapturedAt.Format(time.RFC3339), capture.ExpiresAt.Format(time.RFC3339))
		}
		renderPostgresPromotionQueryNotification(w, capture.RegressionNotification)
	}
	if impact.Before != nil && impact.After != nil {
		_, _ = fmt.Fprintf(w, "    Before %s to %s\n    After  %s to %s\n",
			impact.Before.Start.Format(time.RFC3339Nano), impact.Before.End.Format(time.RFC3339Nano),
			impact.After.Start.Format(time.RFC3339Nano), impact.After.End.Format(time.RFC3339Nano))
	}
	if impact.Comparison != nil {
		renderPostgresQueriesComparison(w, *impact.Comparison)
	} else if impact.RetryAt != nil {
		_, _ = fmt.Fprintf(w, "    Retry at %s with --promotion %s\n", impact.RetryAt.Format(time.RFC3339Nano), impact.PromotionID)
	} else if impact.NextAction != "" {
		_, _ = fmt.Fprintln(w, "    "+impact.NextAction)
	}
}

func renderIncidentConnectionBudget(w io.Writer, b postgresdiagnosis.IncidentConnectionBudget, primaryAction string) {
	_, _ = fmt.Fprintf(w, "  Connection budget: %s (%s)\n", b.Status, b.Code)
	if b.ModeledPeakConnections != nil {
		demand := "modeled peak"
		if b.Enforced != nil && *b.Enforced {
			demand = "reserved connections"
		}
		capacity := "unknown"
		if b.UsableConnections != nil {
			capacity = fmt.Sprint(*b.UsableConnections)
		}
		_, _ = fmt.Fprintf(w, "    %s %d, qualified usable capacity %s\n", demand, *b.ModeledPeakConnections, capacity)
	}
	if b.HeadroomConnections != nil {
		_, _ = fmt.Fprintf(w, "    Connection headroom %d\n", *b.HeadroomConnections)
	}
	if b.CheckedAt != nil && b.ExpiresAt != nil {
		_, _ = fmt.Fprintf(w, "    Checked %s, expires %s\n", b.CheckedAt.Format(time.RFC3339Nano), b.ExpiresAt.Format(time.RFC3339Nano))
	}
	if len(b.Reasons) > 0 {
		_, _ = fmt.Fprintf(w, "    Evidence: %s\n", strings.Join(b.Reasons, ", "))
	}
	if b.NextAction != "" && b.NextAction != primaryAction {
		_, _ = fmt.Fprintf(w, "    Budget next action: %s\n", strings.ReplaceAll(b.NextAction, "_", " "))
	}
}
