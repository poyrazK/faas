// adr: 20261130214124
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const secretGroupUsage = "usage: gregale secret-group list [--org ORG]\n" +
	"       gregale secret-group create NAME [--org ORG]\n" +
	"       gregale secret-group get NAME [--org ORG]\n" +
	"       gregale secret-group delete NAME [--unlink] [--yes] [--org ORG]\n" +
	"       gregale secret-group set NAME (KEY=VALUE ...|--from-stdin|--file PATH) [--restart] [--org ORG]\n" +
	"       gregale secret-group rotate NAME (KEY=VALUE ...|--from-stdin|--file PATH) [--restart] [--org ORG]\n" +
	"       gregale secret-group rotate NAME --undo KEY ... [--restart] [--org ORG]\n" +
	"       gregale secret-group history NAME KEY [--org ORG]\n" +
	"       gregale secret-group unset NAME KEY ... [--purge-history] [--org ORG]\n" +
	"       gregale secret-group version purge NAME KEY ... [--yes] [--org ORG]\n" +
	"       gregale secret-group link NAME (--project P --env E | --app A [--env SCOPE]) [--org ORG]\n" +
	"       gregale secret-group unlink NAME (--project P --env E | --app A [--env SCOPE]) [--org ORG]"

// cmdSecretGroup manages secret groups: named sets of sealed values an
// account or organization shares across projects and apps
// (ADR-20261130214124). Values are write-only.
func cmdSecretGroup(args []string) int {
	if len(args) == 0 {
		args = []string{"list"}
	}
	switch args[0] {
	case "list", "ls":
		return cmdSecretGroupList(args[1:])
	case "create":
		return cmdSecretGroupCreate(args[1:])
	case "get", "show":
		return cmdSecretGroupGet(args[1:])
	case "delete", "rm":
		return cmdSecretGroupDelete(args[1:])
	case "set":
		return cmdSecretGroupWrite(args[1:], false)
	case "rotate":
		return cmdSecretGroupWrite(args[1:], true)
	case "unset":
		return cmdSecretGroupUnset(args[1:])
	case "history":
		return cmdSecretGroupHistory(args[1:])
	case "purge-history":
		return cmdSecretGroupPurgeHistory(args[1:])
	case "link":
		return cmdSecretGroupLink(args[1:], true)
	case "unlink":
		return cmdSecretGroupLink(args[1:], false)
	}
	return unknownSubcommandChoices(os.Stderr, "secret-group", nestedCliCommand("secret-group"), args[0])
}

var secretGroupOrgFlags = []cliFlag{{Name: "org", Value: "ORG", Short: "organization that owns the group (default: your personal account)"}}

var secretGroupTargetFlags = []cliFlag{
	{Name: "project", Value: "PROJECT", Short: "project whose environment receives the keys"},
	{Name: "app", Value: "APP", Short: "app that receives the keys"},
	{Name: "env", Value: "ENV", Short: "project environment with --project; deployment scope with --app (default: default)"},
}

func secretGroupUsageErr() int {
	PrintUsage(os.Stderr, secretGroupUsage, "secret-group")
	return 1
}

// secretGroupFlags parses args with an --org flag plus extra, returning the
// positional arguments; ok is false after printing usage.
func secretGroupFlags(name string, args []string, extra func(*flag.FlagSet)) (org string, positional []string, ok bool) {
	fs := newFlagSet("secret-group "+name, flag.ContinueOnError)
	orgFlag := fs.String("org", "", "organization that owns the group (default: your personal account)")
	if extra != nil {
		extra(fs)
	}
	if err := parseInterspersed(fs, args); err != nil {
		return "", nil, false
	}
	return *orgFlag, fs.Args(), true
}

func cmdSecretGroupList(args []string) int {
	org, positional, ok := secretGroupFlags("list", args, nil)
	if !ok || len(positional) != 0 {
		return secretGroupUsageErr()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	listed, err := client.ListSecretGroups(context.Background(), org)
	if err != nil {
		return printErr("Could not list secret groups", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(listed))
	}
	_, _ = fmt.Fprintf(osStdout, "Secret groups (%d of %d)\n", len(listed.Groups), listed.Limit)
	for _, group := range listed.Groups {
		_, _ = fmt.Fprintf(osStdout, "  %s  %d key(s)  updated %s\n", group.Name, group.Keys, group.UpdatedAt)
	}
	return 0
}

func cmdSecretGroupCreate(args []string) int {
	org, positional, ok := secretGroupFlags("create", args, nil)
	if !ok || len(positional) != 1 {
		return secretGroupUsageErr()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	group, err := client.CreateSecretGroup(context.Background(), org, positional[0])
	if err != nil {
		return printErr("Could not create secret group", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(group))
	}
	_, _ = fmt.Fprintf(osStdout, "Created secret group %s. Add keys with: gregale secret-group set %s KEY=VALUE\n", group.Name, group.Name)
	return 0
}

// secretGroupView is get's JSON: the group, its keys and its links.
type secretGroupView struct {
	api.SecretGroupResponse
	Links []api.SecretGroupLink     `json:"links"`
	Reach []api.SecretGroupReachApp `json:"reach"`
}

func cmdSecretGroupGet(args []string) int {
	org, positional, ok := secretGroupFlags("get", args, nil)
	if !ok || len(positional) != 1 {
		return secretGroupUsageErr()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	group, err := client.GetSecretGroup(ctx, org, positional[0])
	if err != nil {
		return printErr("Could not read secret group", err)
	}
	links, err := client.ListSecretGroupLinks(ctx, org, positional[0])
	if err != nil {
		return printErr("Could not list secret group links", err)
	}
	reach, err := client.SecretGroupReach(ctx, org, positional[0])
	if err != nil {
		return printErr("Could not read where the secret group reaches", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(secretGroupView{SecretGroupResponse: group, Links: links.Links, Reach: reach.Apps}))
	}
	_, _ = fmt.Fprintf(osStdout, "Secret group %s (%d of %d keys)\n", group.Group.Name, len(group.Values), group.KeyLimit)
	for _, value := range group.Values {
		_, _ = fmt.Fprintf(osStdout, "  %s  v%d  updated %s%s\n", value.Key, value.Version, value.UpdatedAt, secretValueAgeSuffix(value.ValueChangedAt, time.Now())+secretSyncedSuffix(value.SyncedBy))
	}
	printGroupRotationDue(ctx, client, org, group.Group.Name)
	if len(links.Links) == 0 {
		_, _ = fmt.Fprintf(osStdout, "Not linked. Link it with: gregale secret-group link %s --project P --env E\n", group.Group.Name)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "Linked to (%d of %d)\n", len(links.Links), links.Limit)
	for _, link := range links.Links {
		_, _ = fmt.Fprintf(osStdout, "  %s\n", secretGroupLinkLabel(link))
	}
	printSecretGroupReach(reach.Apps, nil)
	return 0
}

func secretGroupLinkLabel(link api.SecretGroupLink) string {
	if link.Target == api.SecretGroupTargetEnvironment {
		return "environment " + link.Project + "/" + link.Environment
	}
	return "app " + link.App + " (scope " + link.Scope + ")"
}

func cmdSecretGroupDelete(args []string) int {
	var unlink, yes *bool
	org, positional, ok := secretGroupFlags("delete", args, func(fs *flag.FlagSet) {
		unlink = fs.Bool("unlink", false, "remove every link first; linked apps stop receiving the keys at their next boot")
		yes = fs.Bool("yes", false, "confirm deletion without prompting")
	})
	if !ok || len(positional) != 1 {
		return secretGroupUsageErr()
	}
	name := positional[0]
	if !*yes {
		if code := confirmYesNo("Delete secret group "+name+" and every value it holds?", "--yes", "secret-group delete"); code != 0 {
			return code
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if *unlink {
		links, err := client.ListSecretGroupLinks(ctx, org, name)
		if err != nil {
			return printErr("Could not list secret group links", err)
		}
		for _, link := range links.Links {
			if err := client.UnlinkSecretGroup(ctx, org, name, link.ID); err != nil {
				return printErr("Could not unlink "+secretGroupLinkLabel(link), err)
			}
		}
	}
	if err := client.DeleteSecretGroup(ctx, org, name); err != nil {
		var problem *api.Problem
		if errors.As(err, &problem) && problem.Code == api.CodeSecretGroupLinked {
			return printErr("Secret group is linked", fmt.Errorf("%s still has links; see them with `gregale secret-group get %s`, or pass --unlink", name, name))
		}
		return printErr("Could not delete secret group", err)
	}
	if !jsonOutput {
		_, _ = fmt.Fprintf(osStdout, "Deleted secret group %s.\n", name)
	}
	return 0
}

func cmdSecretGroupWrite(args []string, rotate bool) int {
	var fromStdin, restart, undo *bool
	var file, rotateEvery *string
	verb := "set"
	if rotate {
		verb = "rotate"
	}
	org, positional, ok := secretGroupFlags(verb, args, func(fs *flag.FlagSet) {
		fromStdin = fs.Bool("from-stdin", false, "read KEY=VALUE pairs from stdin (one per line)")
		file = fs.String("file", "", "read KEY=VALUE pairs from a private file")
		restart = fs.Bool("restart", false, "restart every linked app still running an older value")
		rotateEvery = fs.String("rotate-every", "", "also set a rotation policy for each key, such as 90d")
		if rotate {
			undo = fs.Bool("undo", false, "restore each named key's previous value instead of setting a new one")
		}
	})
	if !ok || len(positional) < 1 {
		return secretGroupUsageErr()
	}
	if undo != nil && *undo {
		if *rotateEvery != "" {
			return printErr("Invalid --rotate-every", errors.New("--undo restores earlier values and sets no rotation policy; run gregale secrets rotation set separately"))
		}
		return secretGroupUndo(org, positional, *restart)
	}
	pairs, err := projectSecretPairs(positional[1:], *fromStdin, *file)
	if err != nil {
		return printErr("Invalid secret input", err)
	}
	rotateDays, err := parseRotateEveryFlag(*rotateEvery)
	if err != nil {
		return printErr("Invalid --rotate-every", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	name := positional[0]
	written := make([]api.SecretGroupValueResponse, 0, len(pairs))
	for _, pair := range pairs {
		var out api.SecretGroupValueResponse
		if rotate {
			out, err = client.RotateSecretGroupValue(context.Background(), org, name, pair.Key, pair.Value)
		} else {
			out, err = client.SetSecretGroupValue(context.Background(), org, name, pair.Key, pair.Value)
		}
		if err != nil {
			return printErr("Could not store "+pair.Key+" in secret group "+name, err)
		}
		written = append(written, out)
	}
	// The values are stored: restart and report them before the rotation
	// policy, so a policy that fails never leaves linked apps on the old value.
	receipt, err := secretGroupWriteReceipt(context.Background(), client, org, name, written, *restart)
	if err != nil {
		return printErr("Stored, but could not finish the receipt", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
	} else {
		for _, out := range written {
			_, _ = fmt.Fprintf(osStdout, "Set %s in %s (v%d).\n", out.Value.Key, out.Group, out.Value.Version)
		}
		printSecretGroupReach(receipt.Reach, receipt.Restarted)
	}
	if rotateDays == 0 {
		return 0
	}
	keys := make([]string, len(pairs))
	for i, pair := range pairs {
		keys[i] = pair.Key
	}
	return setRotationPolicies(context.Background(), client, org, api.SecretRotationTarget{Group: name}, keys, rotateDays)
}

// secretGroupReceipt is set's and rotate's JSON: the written keys, every app
// scope the group reaches, and the apps --restart restarted.
type secretGroupReceipt struct {
	Written   []api.SecretGroupValueResponse `json:"written"`
	Reach     []api.SecretGroupReachApp      `json:"reach"`
	Restarted []string                       `json:"restarted,omitempty"`
}

// secretGroupWriteReceipt reads what the group reaches and, with restart,
// restarts each app that still runs an older value, once per app, through the
// fresh restart path that re-reads runtime configuration.
func secretGroupWriteReceipt(ctx context.Context, client *api.Client, org, name string, written []api.SecretGroupValueResponse, restart bool) (secretGroupReceipt, error) {
	receipt := secretGroupReceipt{Written: written}
	reach, err := client.SecretGroupReach(ctx, org, name)
	if err != nil {
		return receipt, err
	}
	receipt.Reach = reach.Apps
	if !restart {
		return receipt, nil
	}
	seen := map[string]bool{}
	for _, app := range reach.Apps {
		if app.StaleInstances == 0 || seen[app.App] {
			continue
		}
		seen[app.App] = true
		if _, err := client.RestartAppFresh(ctx, app.App); err != nil {
			return receipt, fmt.Errorf("restart %s: %w", app.App, err)
		}
		receipt.Restarted = append(receipt.Restarted, app.App)
	}
	return receipt, nil
}

func printSecretGroupReach(reach []api.SecretGroupReachApp, restarted []string) {
	if len(reach) == 0 {
		_, _ = fmt.Fprintln(osStdout, "The group is not linked to any app yet.")
		return
	}
	done := map[string]bool{}
	for _, app := range restarted {
		done[app] = true
	}
	_, _ = fmt.Fprintln(osStdout, "Reaches:")
	stale := 0
	for _, app := range reach {
		status := "up to date"
		switch {
		case app.Instances == 0:
			status = "no running instances; next boot reads the new value"
		case done[app.App]:
			status = "restarting"
		case app.StaleInstances > 0:
			status = fmt.Sprintf("%d of %d instance(s) still on an older value", app.StaleInstances, app.Instances)
			stale++
		}
		_, _ = fmt.Fprintf(osStdout, "  %s (scope %s): %s\n", app.App, app.Scope, status)
		if len(app.OverriddenKeys) > 0 {
			// Prod hunt r106: the app's own value wins over the group's, so
			// "up to date" alone claimed a rotation reached it.
			_, _ = fmt.Fprintf(osStdout, "    keeps its own value for %s; the group's value does not reach it (gregale env unset %s KEY --env %s to use the group's)\n",
				strings.Join(app.OverriddenKeys, ", "), app.App, app.Scope)
		}
	}
	if stale > 0 {
		_, _ = fmt.Fprintln(osStdout, "They pick up the new value at their next boot; pass --restart to restart them now.")
	}
}

func cmdSecretGroupUnset(args []string) int {
	var purge *bool
	org, positional, ok := secretGroupFlags("unset", args, func(fs *flag.FlagSet) {
		purge = fs.Bool("purge-history", false, "also destroy the key's retained earlier values, so rotate --undo cannot bring it back")
	})
	if !ok || len(positional) < 2 {
		return secretGroupUsageErr()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	name := positional[0]
	for _, key := range positional[1:] {
		remove := client.DeleteSecretGroupValue
		if *purge {
			remove = client.DeleteSecretGroupValuePurgingHistory
		}
		if err := remove(context.Background(), org, name, key); err != nil {
			return printErr("Could not remove "+key+" from secret group "+name, err)
		}
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStdout, "Removed %s from %s. Linked services stop receiving it at their next boot.\n", key, name)
		}
	}
	return 0
}

// cmdSecretGroupLink links or unlinks one target. --env names the project
// environment with --project, and the deployment scope with --app.
func cmdSecretGroupLink(args []string, link bool) int {
	var project, app, env *string
	verb := "unlink"
	if link {
		verb = "link"
	}
	org, positional, ok := secretGroupFlags(verb, args, func(fs *flag.FlagSet) {
		project = fs.String("project", "", "project whose environment receives the keys")
		app = fs.String("app", "", "app that receives the keys")
		env = fs.String("env", "", "project environment with --project; deployment scope with --app (default: default)")
	})
	if !ok || len(positional) != 1 || (*project == "") == (*app == "") || (*project != "" && *env == "") {
		return secretGroupUsageErr()
	}
	req := api.CreateSecretGroupLinkRequest{Project: *project, App: *app}
	if *project != "" {
		req.Environment = *env
	} else {
		req.Scope = *env
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	name := positional[0]
	if link {
		return secretGroupLinkCreate(client, org, name, req)
	}
	return secretGroupLinkRemove(client, org, name, req)
}

func secretGroupLinkCreate(client *api.Client, org, name string, req api.CreateSecretGroupLinkRequest) int {
	created, err := client.LinkSecretGroup(context.Background(), org, name, req)
	if err != nil {
		return printErr("Could not link secret group "+name, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(created))
	}
	_, _ = fmt.Fprintf(osStdout, "Linked %s to %s. Services there receive its keys at their next boot.\n", name, secretGroupLinkLabel(created))
	return 0
}

func secretGroupLinkRemove(client *api.Client, org, name string, req api.CreateSecretGroupLinkRequest) int {
	ctx := context.Background()
	links, err := client.ListSecretGroupLinks(ctx, org, name)
	if err != nil {
		return printErr("Could not list secret group links", err)
	}
	scope := req.Scope
	if req.App != "" {
		// The API stores an app link's production aliases ("", default,
		// production) as default.
		scope = state.SecretGroupAppScope(scope)
	}
	for _, link := range links.Links {
		if link.Project != req.Project || link.Environment != req.Environment || link.App != req.App || link.Scope != scope {
			continue
		}
		if err := client.UnlinkSecretGroup(ctx, org, name, link.ID); err != nil {
			return printErr("Could not unlink secret group "+name, err)
		}
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStdout, "Unlinked %s from %s. Services there stop receiving its keys at their next boot.\n", name, secretGroupLinkLabel(link))
		}
		return 0
	}
	return printErr("Secret group link not found", fmt.Errorf("%s is not linked there; see its links with `gregale secret-group get %s`", name, name))
}

// secretGroupUndo restores each key's previous value (ADR-20261130214124 §7)
// and prints the same receipt as rotate.
func secretGroupUndo(org string, positional []string, restart bool) int {
	if len(positional) < 2 {
		return secretGroupUsageErr()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	name := positional[0]
	written := make([]api.SecretGroupValueResponse, 0, len(positional)-1)
	restored := make([]api.SecretGroupValueUndoResponse, 0, len(positional)-1)
	for _, key := range positional[1:] {
		out, err := client.UndoSecretGroupValue(context.Background(), org, name, key)
		if err != nil {
			return printErr("Could not undo "+key+" in secret group "+name, err)
		}
		restored = append(restored, out)
		written = append(written, api.SecretGroupValueResponse{Group: out.Group, Value: out.Value})
	}
	receipt, err := secretGroupWriteReceipt(context.Background(), client, org, name, written, restart)
	if err != nil {
		return printErr("Restored, but could not finish the receipt", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	for _, out := range restored {
		_, _ = fmt.Fprintf(osStdout, "Restored %s in %s to the value from v%d (now v%d).\n",
			out.Value.Key, out.Group, out.Restored.Version, out.Value.Version)
	}
	printSecretGroupReach(receipt.Reach, receipt.Restarted)
	return 0
}

// cmdSecretGroupHistory lists a key's retained earlier values: metadata only.
func cmdSecretGroupHistory(args []string) int {
	org, positional, ok := secretGroupFlags("history", args, nil)
	if !ok || len(positional) != 2 {
		return secretGroupUsageErr()
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSecretGroupValueVersions(context.Background(), org, positional[0], positional[1])
	if err != nil {
		return printErr("Could not read the history of "+positional[1], err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printSecretGroupHistory(out)
	return 0
}

func printSecretGroupHistory(out api.SecretGroupValueVersionsResponse) {
	if out.Current != nil {
		_, _ = fmt.Fprintf(osStdout, "%s in %s: v%d (hash %s), set %s\n", out.Key, out.Group, out.Current.Version, out.Current.ValueHash, out.Current.UpdatedAt)
	} else {
		_, _ = fmt.Fprintf(osStdout, "%s in %s: not set\n", out.Key, out.Group)
	}
	if len(out.Versions) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No earlier values are retained (kept 30 days, at most 10 per key).")
		return
	}
	_, _ = fmt.Fprintln(osStdout, "Earlier values, newest first:")
	for _, v := range out.Versions {
		how := "replaced"
		if v.ReplacedBy == "delete" {
			how = "unset"
		}
		_, _ = fmt.Fprintf(osStdout, "  v%d (hash %s) %s %s\n", v.Version, v.ValueHash, how, v.ReplacedAt)
	}
	_, _ = fmt.Fprintf(osStdout, "Restore the newest with: gregale secret-group rotate %s --undo %s\n", out.Group, out.Key)
}
