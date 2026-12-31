package main

// `gregale agent settings` (dispatched as `web-agents settings`;
// ADR-20261223163000 decision 15): change what an agent says and looks like
// without a deploy.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	webAgentSettingsUsage    = "usage: gregale agent settings <get|set|history|restore|import> [args]"
	webAgentSettingsSetUsage = "usage: gregale agent settings set [--name TEXT] [--greeting TEXT] [--color #RRGGBB] [--instructions TEXT|--instructions-file PATH] " +
		"[--model NAME] [--site ORIGIN]... [--answers-file PATH] [--clear SETTING]... [--app NAME|--path DIR]"
)

func cmdWebAgentSettings(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, webAgentSettingsUsage, "web-agents")
		return 1
	}
	run := map[string]func([]string) int{"get": cmdWebAgentSettingsShow, "set": cmdWebAgentSettingsSet, "history": cmdWebAgentSettingsHistory,
		"restore": cmdWebAgentSettingsRestore, "import": cmdWebAgentSettingsImport}[args[0]]
	if run == nil {
		parent, _ := lookupCliCommand("web-agents")
		return printUnknownSubcommand(os.Stderr, "web-agents settings", parent, args[0])
	}
	return run(args[1:])
}

// webAgentTarget names the agent: an app, or the directory that deploys it.
// An agent made in the dashboard has no directory.
type webAgentTarget struct{ app, dir *string }

func webAgentTargetFlags(fs *flag.FlagSet) webAgentTarget {
	return webAgentTarget{fs.String("app", "", "the agent's app"), fs.String("path", ".", "the agent's directory")}
}

func (t webAgentTarget) client() (string, *api.Client, error) {
	slug := *t.app
	if slug == "" {
		linked, _, err := findProjectContext(*t.dir)
		if errors.Is(err, errProjectContextNotFound) || err == nil && linked.App == "" {
			return "", nil, fmt.Errorf("%s does not deploy an app; name the agent with --app, or its directory with --path", *t.dir)
		}
		if err != nil {
			return "", nil, err
		}
		slug = linked.App
	}
	client, err := authedClient()
	return slug, client, err
}

func cmdWebAgentSettingsShow(args []string) int {
	fs := newFlagSet("web-agents settings get", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return printErr("Invalid agent settings get arguments", errors.New("usage: gregale agent settings get [--app NAME|--path DIR]"))
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot show the settings", err)
	}
	agent, err := client.GetWebAgent(context.Background(), slug)
	if isNotFound(err) {
		return printErr("No live settings", fmt.Errorf("%s has none, so its files decide; make some with gregale agent settings set", slug))
	}
	if err != nil {
		return printErr("Could not read the settings", err)
	}
	return showWebAgent(agent, "")
}

// showWebAgent prints an agent, after done if that says something.
func showWebAgent(agent api.WebAgent, done string) int {
	if jsonOutput {
		return jsonOut(writeJSON(agent))
	}
	out := osStdout
	if done != "" {
		PrintOK(out, "%s", done)
	}
	printWebAgentSettings(out, agent.Settings)
	if site := agent.Site; site != nil {
		_, _ = fmt.Fprintf(out, "Site:          %s, %d pages\n", mcpSafeTerminalText(site.URL), site.Pages)
	}
	_, _ = fmt.Fprintf(out, "Revision:      %d\n", agent.Revision)
	_, _ = fmt.Fprintln(out, webAgentPickup(agent))
	return 0
}

func printWebAgentSettings(out io.Writer, s api.WebAgentSettings) {
	for _, line := range []struct{ name, value string }{
		{"Name", s.Name}, {"Greeting", s.Greeting}, {"Color", s.Color}, {"Model", s.Model}, {"Sites", strings.Join(s.AllowedOrigins, ", ")},
		{"Instructions", firstWebAgentLine(s.Instructions)},
	} {
		if line.value == "" {
			line.value = "from its files"
		}
		_, _ = fmt.Fprintf(out, "%-14s %s\n", line.name+":", mcpSafeTerminalText(line.value))
	}
	_, _ = fmt.Fprintf(out, "Answers:       %d\n", len(s.Answers))
}

func firstWebAgentLine(text string) string {
	line, _, more := strings.Cut(text, "\n")
	if runes := []rune(line); len(runes) > 80 {
		line, more = string(runes[:80]), true
	}
	if more {
		line += " …"
	}
	return line
}

// webAgentPickup says whether visitors get these settings.
func webAgentPickup(agent api.WebAgent) string {
	switch {
	case agent.SeenAt == nil:
		return "The agent has not read them yet. It does when a visitor comes. An agent from before this needs one gregale agent update and a deploy."
	case agent.SeenRevision != agent.Revision:
		return "Visitors get them within seconds."
	}
	return "The agent uses them since " + agent.SeenAt.Local().Format(time.DateTime) + "."
}

type webAgentSetFlags struct {
	name, greeting, color, instructions, instructionsFile, model, answersFile *string
	sites, cleared                                                            repeatedFlag
}

// newWebAgentSetFlags adds a flag for each setting.
func newWebAgentSetFlags(fs *flag.FlagSet) *webAgentSetFlags {
	f := &webAgentSetFlags{name: fs.String("name", "", "the name in the chat"), greeting: fs.String("greeting", "", "the first line in the chat"),
		color: fs.String("color", "", "the chat's color, such as #1f6feb"), instructions: fs.String("instructions", "", "what the agent is told"),
		instructionsFile: fs.String("instructions-file", "", "file holding the instructions"), model: fs.String("model", "", "a Claude model"),
		answersFile: fs.String("answers-file", "", "JSON file holding a list of question and answer")}
	fs.Var(&f.sites, "site", "site that may show the chat; replaces the list (repeat)")
	fs.Var(&f.cleared, "clear", "setting to take from the agent's files again (repeat)")
	return f
}

func cmdWebAgentSettingsSet(args []string) int {
	fs := newFlagSet("web-agents settings set", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	f := newWebAgentSetFlags(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return printErr("Invalid agent settings set arguments", errors.New(webAgentSettingsSetUsage))
	}
	change, err := f.change(fs)
	if err != nil {
		return printErr("Invalid agent settings set arguments", err)
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot change the settings", err)
	}
	agent, err := client.ChangeWebAgent(context.Background(), slug, change)
	if err != nil {
		return printErr("Could not change the settings", err)
	}
	return showWebAgent(agent, "Changed "+slug+", without a deploy")
}

func (f *webAgentSetFlags) change(fs *flag.FlagSet) (api.WebAgentSettingsChange, error) {
	var change api.WebAgentSettingsChange
	given := map[string]bool{}
	fs.Visit(func(set *flag.Flag) { given[set.Name] = true })
	if given["instructions"] && given["instructions-file"] {
		return change, errors.New("pass --instructions or --instructions-file, not both")
	}
	texts := map[string]struct {
		to    **string
		value *string
	}{"name": {&change.Name, f.name}, "greeting": {&change.Greeting, f.greeting}, "color": {&change.Color, f.color},
		"instructions": {&change.Instructions, f.instructions}, "model": {&change.Model, f.model}}
	any := false
	for name, text := range texts {
		if given[name] {
			*text.to, any = text.value, true
		}
	}
	if given["instructions-file"] {
		raw, err := os.ReadFile(*f.instructionsFile)
		if err != nil {
			return change, err
		}
		text := string(raw)
		change.Instructions, any = &text, true
	}
	if given["site"] {
		sites := []string(f.sites)
		change.AllowedOrigins, any = &sites, true
	}
	if given["answers-file"] {
		raw, err := os.ReadFile(*f.answersFile)
		if err != nil {
			return change, err
		}
		if err := json.Unmarshal(raw, &change.Answers); err != nil || change.Answers == nil {
			return change, fmt.Errorf(`%s must hold a list such as [{"question": "Do you ship abroad?", "answer": "Yes, to all of Europe."}]`, *f.answersFile)
		}
		any = true
	}
	for _, name := range f.cleared {
		if err := clearWebAgentSetting(&change, name); err != nil {
			return change, err
		}
		any = true
	}
	if !any {
		return change, errNoWebAgentSetting
	}
	return change, nil
}

// errNoWebAgentSetting means no flag names a setting to change.
var errNoWebAgentSetting = errors.New(webAgentSettingsSetUsage)

func clearWebAgentSetting(change *api.WebAgentSettingsChange, name string) error {
	empty := ""
	taken := errors.New("a setting cannot be both set and cleared: " + name)
	text := map[string]**string{"name": &change.Name, "greeting": &change.Greeting, "color": &change.Color, "instructions": &change.Instructions, "model": &change.Model}[name]
	switch {
	case text != nil && *text != nil, name == "sites" && change.AllowedOrigins != nil, name == "answers" && change.Answers != nil:
		return taken
	case text != nil:
		*text = &empty
	case name == "sites":
		change.AllowedOrigins = &[]string{}
	case name == "answers":
		change.Answers = &[]api.WebAgentAnswer{}
	default:
		return fmt.Errorf("--clear %q is not one of name, greeting, color, instructions, model, sites or answers", name)
	}
	return nil
}

func cmdWebAgentSettingsHistory(args []string) int {
	fs := newFlagSet("web-agents settings history", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return printErr("Invalid agent settings history arguments", errors.New("usage: gregale agent settings history [--app NAME|--path DIR]"))
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot show the history", err)
	}
	versions, err := client.ListWebAgentVersions(context.Background(), slug)
	if err != nil {
		return printErr("Could not read the history", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(versions))
	}
	if len(versions.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "The settings have not changed.")
	}
	for _, v := range versions.Items {
		_, _ = fmt.Fprintf(osStdout, "\nRevision %d, until %s\n", v.Revision, v.ReplacedAt.Local().Format(time.DateTime))
		printWebAgentSettings(osStdout, v.Settings)
	}
	return 0
}

func cmdWebAgentSettingsRestore(args []string) int {
	fs := newFlagSet("web-agents settings restore", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	err := parseInterspersed(fs, args)
	revision, numErr := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil || fs.NArg() != 1 || numErr != nil || revision < 1 {
		return printErr("Invalid agent settings restore arguments", errors.New("usage: gregale agent settings restore <revision> [--app NAME|--path DIR]"))
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot restore the settings", err)
	}
	agent, err := client.RestoreWebAgent(context.Background(), slug, revision)
	if err != nil {
		return printErr("Could not restore the settings", err)
	}
	return showWebAgent(agent, fmt.Sprintf("%s has the settings of revision %d again", slug, revision))
}

func cmdWebAgentSettingsImport(args []string) int {
	fs := newFlagSet("web-agents settings import", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	forget := fs.Bool("forget", false, "delete the pages read earlier")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() > 1 || *forget && fs.NArg() == 1 {
		return printErr("Invalid agent settings import arguments", errors.New("usage: gregale agent settings import [<url>|--forget] [--app NAME|--path DIR]"))
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot read the site", err)
	}
	ctx := context.Background()
	if *forget {
		if err := client.ForgetWebAgentSite(ctx, slug); err != nil {
			return printErr("Could not delete the pages", err)
		}
		return showWebAgentNow(ctx, client, slug, "Deleted the pages of the site")
	}
	agent, err := client.ReadWebAgentSite(ctx, slug, api.ReadWebAgentSiteRequest{URL: fs.Arg(0)})
	if err != nil {
		return printErr("Could not read the site", err)
	}
	return showWebAgent(agent, "Read the site, without a deploy")
}

func showWebAgentNow(ctx context.Context, client *api.Client, slug, done string) int {
	agent, err := client.GetWebAgent(ctx, slug)
	if err != nil {
		return printErr("Could not read the settings", err)
	}
	return showWebAgent(agent, done)
}
