// adr: 20261205144951
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

var secretRotationTargetFlags = []cliFlag{
	{Name: "app", Value: "APP", Short: "app whose key the policy covers"},
	{Name: "scope", Value: "SCOPE", Short: "with --app: deployment scope (default: default)"},
	{Name: "group", Value: "GROUP", Short: "secret group whose key the policy covers"},
	{Name: "project", Value: "PROJECT", Short: "project whose environment key the policy covers (with --env)"},
	{Name: "env", Value: "ENV", Short: "with --project: the project environment"},
	{Name: "default", Short: "the owner default, for every key without its own policy", Bool: true},
	{Name: "org", Value: "ORG", Short: "organization that owns the target (default: your personal account)"},
}

var secretRotationSetFlags = append([]cliFlag{
	{Name: "every", Value: "INTERVAL", Short: "rotation interval, such as 90d, 12w or 1y", Req: true},
}, secretRotationTargetFlags...)

func secretRotationUsageErr() int {
	PrintUsage(os.Stderr, "usage: gregale secrets rotation <set|clear|list> [KEY] (--app APP [--scope S] | --group G | --project P --env E | --default) [--every 90d] [--org ORG]", "secrets")
	return 1
}

func cmdSecretRotation(args []string) int {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "set":
		return secretRotationWrite(args[1:], true)
	case "clear", "rm":
		return secretRotationWrite(args[1:], false)
	case "list", "ls":
		return secretRotationList(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown secrets rotation subcommand %q\n", args[0])
	return secretRotationUsageErr()
}

// secretRotationFlags parses a target, an optional --every and an --org.
func secretRotationFlags(name string, args []string, every bool) (org, interval string, target api.SecretRotationTarget, ok bool) {
	fs := newFlagSet("secrets rotation "+name, flag.ContinueOnError)
	fs.StringVar(&target.App, "app", "", "app whose key the policy covers")
	fs.StringVar(&target.Scope, "scope", "", "deployment scope with --app")
	fs.StringVar(&target.Group, "group", "", "secret group")
	fs.StringVar(&target.Project, "project", "", "project")
	fs.StringVar(&target.Environment, "env", "", "project environment")
	fs.BoolVar(&target.Default, "default", false, "the owner default")
	fs.StringVar(&org, "org", "", "owning organization")
	if every {
		fs.StringVar(&interval, "every", "", "rotation interval")
	}
	if err := parseInterspersed(fs, args); err != nil {
		return "", "", target, false
	}
	switch rest := fs.Args(); {
	case len(rest) == 1 && !target.Default:
		target.Key = rest[0]
	case len(rest) == 0 && target.Default:
	default:
		return "", "", target, false
	}
	return org, interval, target, true
}

func secretRotationWrite(args []string, set bool) int {
	name := map[bool]string{true: "set", false: "clear"}[set]
	org, interval, target, ok := secretRotationFlags(name, args, set)
	if !ok {
		return secretRotationUsageErr()
	}
	days := 0
	if set {
		var err error
		if days, err = api.ParseRotationEvery(interval); err != nil {
			printCommandValidation(os.Stderr, "%v\n", err)
			return 1
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if !set {
		if err := client.DeleteSecretRotationPolicy(context.Background(), org, target); err != nil {
			return printErr("Could not clear rotation policy", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"cleared": true, "target": target}))
		}
		_, _ = fmt.Fprintf(osStdout, "Cleared the rotation policy for %s.\n", rotationTargetLabel(target))
		return 0
	}
	policy, err := client.SetSecretRotationPolicy(context.Background(), org, api.SetSecretRotationPolicyRequest{SecretRotationTarget: target, EveryDays: days})
	if err != nil {
		return printErr("Could not set rotation policy", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(policy))
	}
	_, _ = fmt.Fprintf(osStdout, "%s: rotate every %d days.\n", rotationTargetLabel(target), policy.EveryDays)
	return 0
}

func secretRotationList(args []string) int {
	fs := newFlagSet("secrets rotation list", flag.ContinueOnError)
	org := fs.String("org", "", "owning organization")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return secretRotationUsageErr()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	listed, err := client.ListSecretRotationPolicies(context.Background(), *org)
	if err != nil {
		return printErr("Could not list rotation policies", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(listed))
	}
	if listed.DefaultDays > 0 {
		_, _ = fmt.Fprintf(osStdout, "Owner default: every %d days\n", listed.DefaultDays)
	} else {
		_, _ = fmt.Fprintln(osStdout, "Owner default: none (set one with: gregale secrets rotation set --default --every 90d)")
	}
	for _, p := range listed.Policies {
		if p.Kind != api.SecretRotationKindDefault {
			_, _ = fmt.Fprintf(osStdout, "  %s  every %d days\n", rotationTargetLabel(p.SecretRotationTarget), p.EveryDays)
		}
	}
	return 0
}

// rotationTargetLabel names a target as the CLI addresses it.
func rotationTargetLabel(t api.SecretRotationTarget) string {
	switch {
	case t.Default:
		return "owner default"
	case t.Group != "":
		return "group " + t.Group + " " + t.Key
	case t.Project != "":
		return t.Project + "/" + t.Environment + " " + t.Key
	}
	scope := t.Scope
	if scope == "" {
		scope = api.DefaultEnvScope
	}
	return strings.Join([]string{"app", t.App, "(" + scope + ")", t.Key}, " ")
}

// parseRotateEveryFlag reads a set command's --rotate-every; 0 when unset.
func parseRotateEveryFlag(value string) (int, error) {
	if strings.TrimSpace(value) == "" {
		return 0, nil
	}
	return api.ParseRotationEvery(value)
}

// setRotationPolicies gives each written key a rotation policy after a set
// command saved its values.
func setRotationPolicies(ctx context.Context, client *Client, org string, target api.SecretRotationTarget, keys []string, days int) int {
	for _, key := range keys {
		target.Key = key
		if _, err := client.SetSecretRotationPolicy(ctx, org, api.SetSecretRotationPolicyRequest{SecretRotationTarget: target, EveryDays: days}); err != nil {
			return printErr("Values saved, but the rotation policy for "+key+" was not", err)
		}
		if !jsonOutput {
			PrintOK(osStdout, "%s: rotate every %d days", key, days)
		}
	}
	return 0
}

// secretsRotationAudit is `secrets audit` without --older-than: every key
// with a rotation policy, from the server's report (ADR-20261205144951 §3).
func secretsRotationAudit(org string, failOnOverdue bool) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	report, err := client.SecretRotationReport(context.Background(), org, "")
	if err != nil {
		return printErr("Audit failed", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		renderRotationReport(report)
	}
	if failOnOverdue && report.Overdue > 0 {
		return printErr("Secrets overdue for rotation", fmt.Errorf("%d key(s) are past their rotation policy", report.Overdue))
	}
	if report.Truncated {
		err := fmt.Errorf("the owner has more than %d app secrets; keys past them are not in this report", api.SecretRotationReportAppSecretsMax)
		if failOnOverdue {
			return printErr("Rotation report is incomplete", err)
		}
		PrintWarn(osStderr, "%v", err)
	}
	return 0
}

func renderRotationReport(report api.SecretRotationReportResponse) {
	if len(report.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No keys have a rotation policy. Set one with: gregale secrets rotation set --default --every 90d")
		return
	}
	_, _ = fmt.Fprintf(osStdout, "%d key(s) with a rotation policy: %d overdue, %d due soon\n", len(report.Items), report.Overdue, report.DueSoon)
	for _, item := range report.Items {
		_, _ = fmt.Fprintf(osStdout, "  %-8s  %s  every %dd (%s)  due %s\n", rotationStatusLabel(item), rotationTargetLabel(item.SecretRotationTarget),
			item.EveryDays, item.PolicySource, item.DueAt)
	}
}

func rotationStatusLabel(item api.SecretRotationItem) string {
	switch item.Status {
	case api.SecretRotationStatusOverdue:
		return fmt.Sprintf("OVERDUE %dd", item.OverdueDays)
	case api.SecretRotationStatusDueSoon:
		return "due soon"
	}
	return "ok"
}

// printAppRotationDue follows `env list` with the app scope's own keys that
// are overdue or due soon (ADR-20261205144951 §3). Errors print nothing.
func printAppRotationDue(ctx context.Context, c *Client, app, scope string) {
	report, err := c.AppSecretRotationReport(ctx, app, scope)
	if err != nil {
		return
	}
	printRotationDue(report.Items, func(item api.SecretRotationItem) bool { return item.Kind == api.SecretRotationKindApp })
}

// printGroupRotationDue follows `secret-group get` with the group's keys
// that are overdue or due soon. Errors print nothing.
func printGroupRotationDue(ctx context.Context, c *Client, org, group string) {
	report, err := c.SecretRotationReport(ctx, org, "")
	if err != nil {
		return
	}
	printRotationDue(report.Items, func(item api.SecretRotationItem) bool { return item.Group == group })
}

func printRotationDue(items []api.SecretRotationItem, keep func(api.SecretRotationItem) bool) {
	due := make([]string, 0)
	for _, item := range items {
		if keep(item) && item.Status != api.SecretRotationStatusOK {
			due = append(due, item.Key+" "+strings.ToLower(rotationStatusLabel(item)))
		}
	}
	if len(due) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Rotation: %s. See gregale secrets audit.\n", strings.Join(due, ", "))
	}
}

// overdueSecretsNamed is how many overdue keys a deploy names.
const overdueSecretsNamed = 5

// renderOverdueSecrets warns, after a deploy, about keys the app reads that
// are past their rotation policy (ADR-20261205144951 §4). It never fails the
// deploy: a server without the report, or any error, prints nothing.
func renderOverdueSecrets(ctx context.Context, c *Client, appSlug, scope string) {
	// The legacy build-exit path renders success without a client.
	if jsonOutput || c == nil {
		return
	}
	report, err := c.AppSecretRotationReport(ctx, appSlug, scope)
	if err != nil || report.Overdue == 0 {
		return
	}
	names := make([]string, 0, overdueSecretsNamed+1)
	for _, item := range report.Items {
		if item.Status != api.SecretRotationStatusOverdue || len(names) == overdueSecretsNamed {
			continue
		}
		switch {
		case item.Group != "":
			names = append(names, fmt.Sprintf("%s (group %s, %d days over)", item.Key, item.Group, item.OverdueDays))
		case item.Project != "":
			names = append(names, fmt.Sprintf("%s (%s/%s, %d days over)", item.Key, item.Project, item.Environment, item.OverdueDays))
		default:
			names = append(names, fmt.Sprintf("%s (%d days over)", item.Key, item.OverdueDays))
		}
	}
	if more := report.Overdue - len(names); more > 0 {
		names = append(names, fmt.Sprintf("and %d more", more))
	}
	noun := "secrets are"
	if report.Overdue == 1 {
		noun = "secret is"
	}
	PrintWarn(osStderr, "%d %s overdue for rotation: %s. See gregale secrets audit.", report.Overdue, noun, strings.Join(names, ", "))
}
