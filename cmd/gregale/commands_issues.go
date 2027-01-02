package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const issuesCmdUsage = "usage: gregale debug issue <list|get|assign|resolve|reopen|ignore|merge|split|impact-alert|lifecycle-alerts|compound-alerts|ownership-rules|source-maps|capture|browser-key|browser-map|compare-releases|bulk|tickets|links|teams|views|codeowners|tokens|create-token|revoke-token> --app <slug> [<issue-id>] [--sort recent|impact] [--min-customers N] [flags]"

func cmdIssues(args []string) int {
	if len(args) > 0 && args[0] == "compound-alerts" {
		return cmdIssueCompoundAlerts(args[1:])
	}
	if len(args) > 0 && args[0] == "lifecycle-alerts" {
		return cmdIssueLifecycleAlerts(args[1:])
	}
	if len(args) > 0 && args[0] == "tickets" {
		return cmdIssueTickets(args[1:])
	}
	if len(args) > 0 && args[0] == "links" {
		return cmdIssueTrackerLinks(args[1:])
	}
	if len(args) > 0 && args[0] == "customers" {
		return cmdIssueCustomers(args[1:])
	}
	if len(args) > 0 && args[0] == "teams" {
		return cmdIssueTeams(args[1:])
	}
	if len(args) > 0 && args[0] == "codeowners" {
		return cmdIssueCodeowners(args[1:])
	}
	if len(args) > 0 && args[0] == "views" {
		return cmdIssueSavedViews(args[1:])
	}
	if len(args) > 0 && (args[0] == "compare-releases" || args[0] == "bulk") {
		return cmdIssueTriage(args)
	}
	if len(args) > 0 && (args[0] == "explain" || args[0] == "explanations") {
		return cmdIssueExplain(args[0], args[1:])
	}
	if len(args) > 0 && slices.Contains([]string{"fix", "fixes", "fix-show", "fix-open-pr"}, args[0]) {
		return cmdIssueFix(args[0], args[1:])
	}
	if len(args) > 0 && args[0] == "browser-key" {
		return cmdIssueBrowserKey(args[1:])
	}
	if len(args) > 0 && args[0] == "browser-map" {
		return cmdIssueBrowserMap(args[1:])
	}
	if len(args) > 0 && args[0] == "capture" {
		return cmdIssueCapture(args[1:])
	}
	if len(args) > 0 && args[0] == "source-maps" {
		return cmdIssueSourceMaps(args[1:])
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		PrintUsage(os.Stderr, issuesCmdUsage, "issues")
		if len(args) > 0 {
			return 0
		}
		return 1
	}
	if args[0] == "get" || args[0] == "resolve" || args[0] == "ignore" || args[0] == "reopen" || args[0] == "assign" {
		for _, arg := range args[1:] {
			if arg == "--interactive" || strings.HasPrefix(arg, "--interactive=") {
				if args[0] == "assign" {
					return cmdIssuesAssignInteractive(args[1:])
				}
				if args[0] == "reopen" {
					return cmdIssuesReopenInteractive(args[1:])
				}
				if args[0] == "ignore" {
					return cmdIssuesIgnoreInteractive(args[1:])
				}
				if args[0] == "resolve" {
					return cmdIssuesResolveInteractive(args[1:])
				}
				return cmdIssuesGetInteractive(args[1:])
			}
		}
	}
	action := args[0]
	if !issueActions[action] && !strings.HasPrefix(action, "-") {
		printCommandValidation(os.Stderr, "unknown issues subcommand %q\n", action)
		return unknownSubcommandChoices(os.Stderr, "issues", nestedCliCommand("issues"), action)
	}
	fs := newFlagSet("issues "+action, flag.ContinueOnError)
	app := fs.String("app", "", "application slug")
	stateFilter := fs.String("state", "", "open, resolved, or ignored")
	environment := fs.String("environment", "", "environment filter or token environment")
	fs.StringVar(environment, "env", "", "alias for --environment")
	limit := fs.Int("limit", 0, "list: stop after this many issues, following pages as needed")
	all := fs.Bool("all", false, "list: follow every page")
	yes := fs.Bool("yes", false, "delete: confirm deleting the issue and its events")
	cursor := fs.String("cursor", "", "issue-list or occurrence pagination cursor")
	releaseCursor := fs.String("release-cursor", "", "release history cursor")
	activityCursor := fs.String("activity-cursor", "", "activity history cursor")
	since := fs.String("since", "", "evidence window start: RFC3339 time or a duration such as 7d or 36h (default: last 24h)")
	deployment := fs.String("deployment", "", "fixed or token-bound deployment UUID")
	targetIssue := fs.String("target", "", "merge destination issue UUID")
	memberIssue := fs.String("member", "", "original group UUID to split out")
	team := fs.String("team", "", "team UUID for assignment or inbox filter")
	assignee := fs.String("assignee", "", "list filter: me, unassigned, or account UUID; assignment owner UUID (empty unassigns)")
	sortBy := fs.String("sort", "", "list order: recent (default) or impact by verified customers in 24h")
	tag := fs.String("tag", "", "list filter: allowed operational key=value")
	minCustomers := fs.Int64("min-customers", 0, "list filter: minimum verified customers affected in 24h")
	until := fs.String("until", "", "ignore until: RFC3339 time or a duration such as 7d (at most 90 days)")
	name := fs.String("name", "issues", "ingest token name")
	expires := fs.Duration("expires-in", 24*time.Hour, "ingest token lifetime (max 90 days)")
	rulesFile := fs.String("rules-file", "", "JSON policy file for ownership-rules or frequency-alerts; omit to read the current policy")
	flags, positionals := normalizeDebugFlagArgs(args[1:], map[string]bool{"app": true, "state": true, "environment": true, "cursor": true, "release-cursor": true, "activity-cursor": true, "since": true, "deployment": true, "target": true, "member": true, "team": true, "assignee": true, "sort": true, "min-customers": true, "tag": true, "until": true, "name": true, "expires-in": true, "rules-file": true, "env": true, "limit": true})
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if *app == "" {
		PrintUsage(os.Stderr, issuesCmdUsage, "issues")
		return 1
	}
	impactThresholdSpecified := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "min-customers" {
			impactThresholdSpecified = true
		}
	})
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch action {
	case "list":
		if len(positionals) != 0 {
			return issueCLIUsage()
		}
		if *sortBy != "" && *sortBy != "recent" && *sortBy != "impact" {
			return printErr("Invalid issue sort", fmt.Errorf("sort must be recent or impact"))
		}
		if *minCustomers < 0 {
			return printErr("Invalid customer threshold", fmt.Errorf("min-customers must be non-negative"))
		}
		if *limit < 0 {
			return printErr("Invalid issue limit", fmt.Errorf("limit must be non-negative"))
		}
		out, err := listIssuePages(ctx, c, *app, api.IssueListOptions{
			State: *stateFilter, Environment: *environment, Assignee: *assignee, Team: *team,
			Sort: *sortBy, MinCustomers: *minCustomers, Tag: *tag, Cursor: *cursor,
		}, *limit, *all)
		if err != nil {
			return printErr("Could not list issues", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(out))
		}
		w := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
		if _, err := fmt.Fprintln(w, "ID\tSTATE\tOWNER\tVERIFIED CUSTOMERS (24H)\tEVENTS (24H)\tUNATTRIBUTED (24H)\tEVENTS\tRECURRENCES\tLAST SEEN\tTITLE"); err != nil {
			return printErr("Could not write issues", err)
		}
		for _, i := range out.Items {
			owner := i.AssigneeAccountID
			if i.AssigneeTeamID != "" {
				owner = "team:" + i.AssigneeTeamID
			}
			if owner == "" {
				owner = "unassigned"
			}
			identified, observed, unattributed := "—", "—", "—"
			if i.Impact24h != nil {
				identified = issueCustomerCount(*i.Impact24h)
				observed = fmt.Sprint(i.Impact24h.ObservedEvents)
				unattributed = fmt.Sprint(i.Impact24h.UnattributedEvents)
			}
			if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\n", i.ID, i.State, owner, identified, observed, unattributed, i.EventCount, i.RegressionCount, i.LastSeenAt.Format(time.RFC3339), i.Title); err != nil {
				return printErr("Could not write issues", err)
			}
		}
		if err := w.Flush(); err != nil {
			return printErr("Could not write issues", err)
		}
		if out.NextCursor != "" {
			if _, err := fmt.Fprintf(osStdout, "Next cursor: %s (or --all for every page)\n", out.NextCursor); err != nil {
				return printErr("Could not write issue cursor", err)
			}
		}
		if out.AutomaticCapture != nil && out.AutomaticCapture.Suggested {
			_, _ = fmt.Fprintf(osStdout, "\nHTTP 5xx issues have no stack trace. In a Node or Python app, Gregale can capture the errors behind them, with no code:\n  gregale debug issue capture enable --app %s\n", *app)
		}
		return 0
	case "get":
		if len(positionals) != 1 {
			return issueCLIUsage()
		}
		window, err := issueTimeArg(*since, -1)
		if err != nil {
			return printErr("Invalid --since", err)
		}
		out, err := c.GetIssuePage(ctx, *app, positionals[0], window, *cursor, *releaseCursor, *activityCursor)
		if err != nil {
			return printErr("Could not read issue", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(out))
		}
		renderIssueDetail(osStdout, out)
		if *since == "" && len(out.Events) == 0 && out.Issue.EventCount > 0 {
			// r120: an issue with hundreds of events showed no evidence because
			// the default window is the last 24 hours.
			_, _ = fmt.Fprintf(osStdout, "\nNo events in the last 24 hours. Older evidence: --since 7d (or an RFC3339 time).\n")
		}
		return 0
	case "impact-alert":
		if len(positionals) != 0 {
			return issueCLIUsage()
		}
		var policy api.IssueImpactAlertPolicy
		if impactThresholdSpecified {
			if *minCustomers < 0 || *minCustomers > api.IssueImpactAlertMaxCustomers {
				return printErr("Invalid customer threshold", fmt.Errorf("min-customers must be between 0 and %d", api.IssueImpactAlertMaxCustomers))
			}
			policy, err = c.SetIssueImpactAlertPolicy(ctx, *app, api.UpdateIssueImpactAlertPolicyRequest{MinimumCustomers: *minCustomers})
		} else {
			policy, err = c.GetIssueImpactAlertPolicy(ctx, *app)
		}
		if err != nil {
			return printErr("Could not read impact alert policy", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(policy))
		}
		if !policy.Enabled {
			PrintOK(osStdout, "Customer-impact alerts are disabled.")
			return 0
		}
		PrintOK(osStdout, "Customer-impact alerts fire at %d verified customers within 24 hours.", policy.MinimumCustomers)
		return 0
	case "ownership-rules":
		if len(positionals) != 0 {
			return issueCLIUsage()
		}
		var policy api.IssueOwnershipRules
		if *rulesFile == "" {
			policy, err = c.GetIssueOwnershipRules(ctx, *app)
		} else {
			var raw []byte
			if *rulesFile == "-" {
				raw, err = io.ReadAll(os.Stdin)
			} else {
				raw, err = os.ReadFile(*rulesFile)
			}
			if err != nil {
				return printErr("Could not read ownership-rules file", err)
			}
			if err = json.Unmarshal(raw, &policy); err != nil {
				return printErr("Invalid ownership-rules JSON", err)
			}
			policy, err = c.SetIssueOwnershipRules(ctx, *app, policy)
		}
		if err != nil {
			return printErr("Could not read ownership rules", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(policy))
		}
		if len(policy.Rules) == 0 {
			PrintOK(osStdout, "Automatic issue assignment is disabled.")
			return 0
		}
		for i, rule := range policy.Rules {
			matchers := make([]string, 0, 3)
			if rule.ExceptionType != "" {
				matchers = append(matchers, "exception="+rule.ExceptionType)
			}
			if rule.SourceKind != "" {
				matchers = append(matchers, "source="+rule.SourceKind)
			}
			if rule.RoutePrefix != "" {
				matchers = append(matchers, "route="+rule.RoutePrefix)
			}
			if _, err := fmt.Fprintf(osStdout, "%d. %s -> %s\n", i+1, strings.Join(matchers, " & "), issueRuleTargetLabel(rule)); err != nil {
				return printErr("Could not write ownership rules", err)
			}
		}
		return 0
	case "assign", "resolve", "reopen", "ignore", "merge", "split":
		if len(positionals) != 1 {
			return issueCLIUsage()
		}
		// production-us hunt #4: `issues resolve <id>` reached the server and
		// came back "resolution requires fixed_deployment_id", a field name
		// the CLI never mentions.
		if action == "resolve" && strings.TrimSpace(*deployment) == "" {
			return printErr("Invalid issue resolution", errors.New("--deployment <uuid|vN> is required: name the deployment that fixed the issue"))
		}
		// `--deployment v4` reached the server as a non-UUID and came back
		// "resolution requires fixed_deployment_id"; resolve a revision the
		// way traffic and deployment commands do (Hunt 12 H12-50).
		if action == "resolve" {
			resolved, err := resolveDeploymentReadArg(ctx, c, *app, strings.TrimSpace(*deployment))
			if err != nil {
				return printErr("Could not resolve the fixing deployment", err)
			}
			*deployment = resolved
		}
		if action == "merge" && strings.TrimSpace(*targetIssue) == "" || action == "split" && strings.TrimSpace(*memberIssue) == "" {
			return printErr("Invalid issue regrouping", errors.New("merge requires --target <uuid>; split requires --member <uuid>"))
		}
		if action == "ignore" && strings.TrimSpace(*until) == "" {
			return printErr("Invalid issue ignore", errors.New("--until is required: an RFC3339 time or a duration such as 7d, at most 90 days ahead"))
		}
		if action == "assign" && *assignee == "me" {
			// r122: list and views accept `me`; assignment needs the account UUID.
			me, err := c.Whoami(ctx)
			if err != nil {
				return printErr("Could not resolve --assignee me", err)
			}
			*assignee = me.ID
		}
		in := api.IssueActionRequest{Action: action, AssigneeAccountID: *assignee, AssigneeTeamID: *team, FixedDeploymentID: *deployment, TargetIssueID: *targetIssue, MemberIssueID: *memberIssue}
		if *until != "" {
			raw, err := issueTimeArg(*until, 1)
			if err != nil {
				return printErr("Invalid ignore time", err)
			}
			v, _ := time.Parse(time.RFC3339, raw)
			in.IgnoredUntil = &v
		}
		out, err := c.ActOnIssue(ctx, *app, positionals[0], in)
		if err != nil {
			return printErr("Could not update issue", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(out))
		}
		if action == "merge" || action == "split" {
			PrintOK(osStdout, "Grouping updated. Issue %s has %d observed events.", out.ID, out.EventCount)
		} else {
			PrintOK(osStdout, "Issue %s is %s.", out.ID, out.State)
		}
		return 0
	case "create-token":
		if len(positionals) != 0 {
			return issueCLIUsage()
		}
		if strings.TrimSpace(*deployment) == "" {
			return printErr("Invalid ingest token", errors.New("--release <uuid|vN> is required: name the deployment that reports with this token"))
		}
		if *expires <= 0 || *expires > api.IssueMaxTokenLifetime {
			return printErr("Invalid ingest token", fmt.Errorf("--expires-in must be between 1s and %s", api.IssueMaxTokenLifetime))
		}
		resolved, err := resolveDeploymentReadArg(ctx, c, *app, strings.TrimSpace(*deployment))
		if err != nil {
			return printErr("Could not resolve the token's deployment", err)
		}
		out, err := c.CreateIssueIngestToken(ctx, *app, api.CreateIssueIngestTokenRequest{Name: *name, DeploymentID: resolved, Environment: *environment, ExpiresAt: time.Now().UTC().Add(*expires)})
		if err != nil {
			return printErr("Could not create ingest token", err)
		}
		return jsonOut(writeJSON(out))
	case "tokens":
		if len(positionals) != 0 {
			return issueCLIUsage()
		}
		out, err := c.ListIssueIngestTokens(ctx, *app)
		if err != nil {
			return printErr("Could not list ingest tokens", err)
		}
		return jsonOut(writeJSON(out))
	case "delete":
		if len(positionals) != 1 {
			return issueCLIUsage()
		}
		if !*yes {
			return printErr("Not deleted", fmt.Errorf("deleting issue %s removes it and its retained events; pass --yes to confirm", positionals[0]))
		}
		if err := c.DeleteIssue(ctx, *app, positionals[0]); err != nil {
			return printErr("Could not delete issue", err)
		}
		PrintOK(osStdout, "Issue %s deleted.", positionals[0])
		return 0
	case "frequency-alerts":
		if len(positionals) != 0 {
			return issueCLIUsage()
		}
		return issueFrequencyAlerts(ctx, c, *app, *rulesFile)
	case "revoke-token":
		if len(positionals) != 1 {
			return issueCLIUsage()
		}
		if err := c.RevokeIssueIngestToken(ctx, *app, positionals[0]); err != nil {
			return printErr("Could not revoke ingest token", err)
		}
		PrintOK(osStdout, "Ingest token revoked.")
		return 0
	default:
		return issueCLIUsage()
	}
}

// issueCustomerCount shows "unavailable" rather than a bare 0 when none of
// the window's events could be attributed to a verified customer: the app
// does not use Gregale API consumer keys or platform tenants (r140).
func issueCustomerCount(impact api.IssueImpactSummary) string {
	if impact.IdentifiedCustomers == 0 && impact.ObservedEvents > 0 && impact.UnattributedEvents >= impact.ObservedEvents {
		return "unavailable"
	}
	return fmt.Sprint(impact.IdentifiedCustomers)
}

func issueCLIUsage() int { PrintUsage(os.Stderr, issuesCmdUsage, "issues"); return 1 }

// issueActions are the verbs cmdIssues's flag-parsing switch handles; the
// others are routed before it.
var issueActions = map[string]bool{
	"list": true, "get": true, "impact-alert": true, "ownership-rules": true,
	"assign": true, "resolve": true, "reopen": true, "ignore": true, "merge": true, "split": true,
	"create-token": true, "tokens": true, "revoke-token": true, "delete": true, "frequency-alerts": true,
}

func issueRuleTargetLabel(rule api.IssueOwnershipRule) string {
	if rule.AssigneeTeamID != "" {
		return "team:" + rule.AssigneeTeamID
	}
	return rule.AssigneeAccountID
}
