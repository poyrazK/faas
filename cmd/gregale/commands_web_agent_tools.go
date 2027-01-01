package main

// `gregale agent tools` (dispatched as `web-agents tools`; ADR-20261223163000
// decision 18): let the agent use the actions of an MCP server or an API
// without writing code.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"golang.org/x/term"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	webAgentToolsUsage        = "usage: gregale agent tools <list|inspect|connect|disconnect> [args]"
	webAgentToolsInspectUsage = "usage: gregale agent tools inspect --mcp URL|--openapi FILE|URL [--server URL] [--key-env NAME|--key-stdin|--key-file PATH] [--app NAME|--path DIR]"
	webAgentToolsConnectUsage = "usage: gregale agent tools connect <name> --mcp URL|--openapi FILE|URL [--server URL] --allow ACTION...|--allow-reads " +
		"[--read-only ACTION]... [--ask ACTION]... [--signed-in ACTION]... [--user-field INPUT=user.id]... [--key-env NAME|--key-stdin|--key-file PATH|--integration ID] [--app NAME|--path DIR]"
)

func cmdWebAgentTools(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, webAgentToolsUsage, "web-agents")
		return 1
	}
	run := map[string]func([]string) int{"list": cmdWebAgentToolsList, "inspect": cmdWebAgentToolsInspect, "connect": cmdWebAgentToolsConnect,
		"disconnect": cmdWebAgentToolsDisconnect}[args[0]]
	if run == nil {
		parent, _ := lookupCliCommand("web-agents")
		return printUnknownSubcommand(os.Stderr, "web-agents tools", parent, args[0])
	}
	return run(args[1:])
}

func cmdWebAgentToolsList(args []string) int {
	fs := newFlagSet("web-agents tools list", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return printErr("Invalid agent tools list arguments", errors.New("usage: gregale agent tools list [--app NAME|--path DIR]"))
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot list the services", err)
	}
	agent, err := client.GetWebAgent(context.Background(), slug)
	if err != nil && !isNotFound(err) {
		return printErr("Could not read the services", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"services": append([]api.WebAgentService{}, agent.Services...)}))
	}
	if len(agent.Services) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No services yet. See what one can do: gregale agent tools inspect --mcp https://mcp.example.com/mcp")
	}
	for _, service := range agent.Services {
		printWebAgentService(osStdout, service)
	}
	return 0
}

func printWebAgentService(out io.Writer, service api.WebAgentService) {
	key := ""
	if service.IntegrationID != "" {
		key = ", with a key in Gregale's gateway"
	}
	_, _ = fmt.Fprintf(out, "%s: %s%s\n", mcpSafeTerminalText(service.Name), mcpSafeTerminalText(service.URL), key)
	for _, action := range service.Actions {
		var notes []string
		if action.Ask {
			notes = append(notes, "asks the visitor first")
		}
		if action.SignedIn {
			notes = append(notes, "signed-in visitors only")
		}
		for _, input := range slices.Sorted(maps.Keys(action.Fill)) {
			notes = append(notes, input+" is "+action.Fill[input])
		}
		_, _ = fmt.Fprintf(out, "  %s", mcpSafeTerminalText(action.Name))
		if len(notes) > 0 {
			_, _ = fmt.Fprintf(out, " (%s)", mcpSafeTerminalText(strings.Join(notes, "; ")))
		}
		_, _ = fmt.Fprintln(out)
	}
}

// webAgentSourceFlags say where a service is and where its key comes from.
type webAgentSourceFlags struct {
	mcp, openapi, server, keyEnv, keyFile *string
	keyStdin                              *bool
}

func newWebAgentSourceFlags(fs *flag.FlagSet) webAgentSourceFlags {
	return webAgentSourceFlags{mcp: fs.String("mcp", "", "address of an MCP server"), openapi: fs.String("openapi", "", "OpenAPI file, or its address"),
		server: fs.String("server", "", "the API's address, when its OpenAPI file does not say it"), keyEnv: fs.String("key-env", "", "environment variable holding the service's key"),
		keyStdin: fs.Bool("key-stdin", false, "read the service's key from stdin"), keyFile: fs.String("key-file", "", "file holding the service's key")}
}

func (f webAgentSourceFlags) source() (api.WebAgentServiceSource, error) {
	source := api.WebAgentServiceSource{MCP: *f.mcp, Server: *f.server}
	if (*f.mcp == "") == (*f.openapi == "") {
		return source, errors.New("pass --mcp with the address of an MCP server, or --openapi with an OpenAPI file or its address")
	}
	switch {
	case strings.HasPrefix(*f.openapi, "https://"):
		source.OpenAPIURL = *f.openapi
	case *f.openapi != "":
		raw, err := os.ReadFile(*f.openapi)
		if err != nil {
			return source, err
		}
		if len(raw) > api.WebAgentServiceDocumentMaxBytes {
			return source, fmt.Errorf("%s is larger than %d bytes", *f.openapi, api.WebAgentServiceDocumentMaxBytes)
		}
		source.OpenAPI = string(raw)
	}
	key, err := readAIProviderKey("", "", *f.keyEnv, *f.keyStdin, *f.keyFile, true)
	source.Authorization = key
	return source, err
}

// inspect reads the service, and asks a person for the key it turns out to
// need.
func (f webAgentSourceFlags) inspect(ctx context.Context, client *api.Client, slug string, source *api.WebAgentServiceSource, hasKey bool) (api.WebAgentServiceOffer, error) {
	offer, err := client.InspectWebAgentService(ctx, slug, *source)
	var ae *api.APIError
	missing := err == nil && offer.NeedsKey || errors.As(err, &ae) && ae.Problem.Title == "The service needs a key"
	if !missing || hasKey || source.Authorization != "" || !webAgentPlaces.Terminal() {
		return offer, err
	}
	_, _ = fmt.Fprint(osStderr, "The service's key (not shown; Gregale seals it, and the agent never sees it): ")
	raw, readErr := term.ReadPassword(int(os.Stdin.Fd()))
	_, _ = fmt.Fprintln(osStderr)
	if source.Authorization = strings.TrimSpace(string(raw)); readErr != nil || source.Authorization == "" {
		return offer, errors.Join(readErr, errors.New("no key entered"))
	}
	if err == nil {
		return offer, nil
	}
	return client.InspectWebAgentService(ctx, slug, *source)
}

func cmdWebAgentToolsInspect(args []string) int {
	fs := newFlagSet("web-agents tools inspect", flag.ContinueOnError)
	target, from := webAgentTargetFlags(fs), newWebAgentSourceFlags(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return printErr("Invalid agent tools inspect arguments", errors.New(webAgentToolsInspectUsage))
	}
	source, err := from.source()
	if err != nil {
		return printErr("Invalid agent tools inspect arguments", err)
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot read the service", err)
	}
	// An OpenAPI file shows its actions without a key.
	offer, err := from.inspect(context.Background(), client, slug, &source, source.MCP == "")
	if err != nil {
		return printErr("Could not read the service", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(offer))
	}
	printWebAgentOffer(osStdout, offer)
	_, _ = fmt.Fprintln(osStdout, "\nLet the agent use some: gregale agent tools connect NAME, with the same flags and --allow ACTION for each.")
	return 0
}

func printWebAgentOffer(out io.Writer, offer api.WebAgentServiceOffer) {
	title := offer.Title
	if title == "" {
		title = offer.URL
	}
	_, _ = fmt.Fprintf(out, "%s can do this:\n", mcpSafeTerminalText(title))
	for _, action := range offer.Actions {
		kind := "changes something"
		if action.ReadOnly {
			kind = "reads"
		}
		text := action.Title
		if text == "" {
			text = firstWebAgentLine(action.Description)
		}
		_, _ = fmt.Fprintf(out, "  %-32s %-18s %s\n", mcpSafeTerminalText(action.Name), kind, mcpSafeTerminalText(text))
	}
	for _, skip := range offer.Skipped {
		_, _ = fmt.Fprintf(out, "  %-32s %-18s %s\n", mcpSafeTerminalText(skip.Name), "cannot be used", mcpSafeTerminalText(skip.Reason))
	}
	if offer.NeedsKey {
		_, _ = fmt.Fprintln(out, "It needs a key.")
	}
}

// webAgentChoiceFlags say which actions the agent may use, and how.
type webAgentChoiceFlags struct {
	allow, readOnly, ask, signedIn, fields repeatedFlag
	reads                                  *bool
}

func newWebAgentChoiceFlags(fs *flag.FlagSet) *webAgentChoiceFlags {
	f := &webAgentChoiceFlags{reads: fs.Bool("allow-reads", false, "allow every action that the service says changes nothing")}
	fs.Var(&f.allow, "allow", "action the agent may use (repeat)")
	fs.Var(&f.readOnly, "read-only", "allowed action that changes nothing, so the visitor is not asked (repeat)")
	fs.Var(&f.ask, "ask", "allowed read that asks the visitor first too (repeat)")
	fs.Var(&f.signedIn, "signed-in", "allowed action only for visitors your site signed in (repeat)")
	fs.Var(&f.fields, "user-field", "input set from the signed-in visitor, such as customer_id=user.id (repeat)")
	return f
}

// choices turns the flags into what the API takes. An input named by
// --user-field is set in every allowed action that has it.
func (f *webAgentChoiceFlags) choices(offer api.WebAgentServiceOffer) ([]api.WebAgentServiceChoice, error) {
	allowed := slices.Clone([]string(f.allow))
	for _, action := range offer.Actions {
		if *f.reads && action.ReadOnly && !slices.Contains(allowed, action.Name) {
			allowed = append(allowed, action.Name)
		}
	}
	for flagName, list := range map[string]repeatedFlag{"read-only": f.readOnly, "ask": f.ask, "signed-in": f.signedIn} {
		for _, name := range list {
			if !slices.Contains(allowed, name) {
				return nil, fmt.Errorf("--%s names %s, which is not allowed; add --allow %s", flagName, name, name)
			}
		}
	}
	out := make([]api.WebAgentServiceChoice, 0, len(allowed))
	for _, name := range allowed {
		out = append(out, api.WebAgentServiceChoice{Name: name, ReadOnly: slices.Contains(f.readOnly, name), Ask: slices.Contains(f.ask, name), SignedIn: slices.Contains(f.signedIn, name)})
	}
	for _, field := range f.fields {
		input, from, ok := strings.Cut(field, "=")
		if !ok || input == "" || from == "" {
			return nil, fmt.Errorf("--user-field %q must look like customer_id=user.id", field)
		}
		used := false
		for i := range out {
			at := slices.IndexFunc(offer.Actions, func(a api.WebAgentServiceActionOffer) bool { return a.Name == out[i].Name })
			if at < 0 || !webAgentActionTakes(offer.Actions[at].InputSchema, input) {
				continue
			}
			if out[i].Fill == nil {
				out[i].Fill = map[string]string{}
			}
			out[i].Fill[input], used = from, true
		}
		if !used {
			return nil, fmt.Errorf("no allowed action takes %s", input)
		}
	}
	return out, nil
}

// webAgentActionTakes looks for an input by its name, or as body.NAME.
func webAgentActionTakes(raw json.RawMessage, input string) bool {
	type object struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	var schema, body object
	if json.Unmarshal(raw, &schema) != nil {
		return false
	}
	inner, ok := strings.CutPrefix(input, "body.")
	if !ok {
		return schema.Properties[input] != nil
	}
	return json.Unmarshal(schema.Properties["body"], &body) == nil && body.Properties[inner] != nil
}

func cmdWebAgentToolsConnect(args []string) int {
	fs := newFlagSet("web-agents tools connect", flag.ContinueOnError)
	target, from, pick := webAgentTargetFlags(fs), newWebAgentSourceFlags(fs), newWebAgentChoiceFlags(fs)
	integration := fs.String("integration", "", "existing integration that holds the key of an OpenAPI service")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 {
		return printErr("Invalid agent tools connect arguments", errors.New(webAgentToolsConnectUsage))
	}
	source, err := from.source()
	if err == nil && *integration != "" && (source.Authorization != "" || source.MCP != "") {
		err = errors.New("--integration is for an OpenAPI service, without a key")
	}
	if err != nil {
		return printErr("Invalid agent tools connect arguments", err)
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot connect the service", err)
	}
	ctx, name := context.Background(), fs.Arg(0)
	before, err := client.GetWebAgent(ctx, slug)
	if err != nil && !isNotFound(err) {
		return printErr("Could not read the agent", err)
	}
	// A service that was connected before may have its key already.
	known := slices.ContainsFunc(before.Services, func(s api.WebAgentService) bool { return s.Name == name && s.IntegrationID != "" })
	offer, err := from.inspect(ctx, client, slug, &source, *integration != "" || known && source.MCP == "")
	if err != nil {
		return printErr("Could not read the service", err)
	}
	if len(pick.allow) == 0 && !*pick.reads {
		if !jsonOutput {
			printWebAgentOffer(osStdout, offer)
		}
		return printErr("Nothing is connected yet", errors.New("say what the agent may use: --allow ACTION for each, or --allow-reads for everything that changes nothing"))
	}
	choices, err := pick.choices(offer)
	if err != nil {
		return printErr("Invalid agent tools connect arguments", err)
	}
	agent, err := client.ConnectWebAgentService(ctx, slug, name, api.ConnectWebAgentServiceRequest{WebAgentServiceSource: source, IntegrationID: *integration, Actions: choices})
	if err != nil {
		return printErr("Could not connect the service", err)
	}
	return showConnectedService(ctx, agent, name)
}

func showConnectedService(ctx context.Context, agent api.WebAgent, name string) int {
	if jsonOutput {
		return jsonOut(writeJSON(agent))
	}
	PrintOK(osStdout, "%s can use %s, without a deploy", agent.App, name)
	for _, service := range agent.Services {
		if service.Name == name {
			printWebAgentService(osStdout, service)
		}
	}
	c := &webAgentConnect{url: strings.TrimRight(agent.URL, "/")}
	config, ok, err := c.running(ctx)
	if _, knows := config["services"]; err == nil && !(ok && knows) {
		how := "gregale agent update in its directory, then gregale deploy --rollout immediate"
		if agent.Hosted {
			how = "gregale agent update --app " + agent.App
		}
		PrintWarn(osStderr, "The running agent is from an older version, which does not use services. Bring it up to date: %s", how)
	}
	return 0
}

func cmdWebAgentToolsDisconnect(args []string) int {
	fs := newFlagSet("web-agents tools disconnect", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 {
		return printErr("Invalid agent tools disconnect arguments", errors.New("usage: gregale agent tools disconnect <name> [--app NAME|--path DIR]"))
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot disconnect the service", err)
	}
	if err := client.DisconnectWebAgentService(context.Background(), slug, fs.Arg(0)); err != nil {
		return printErr("Could not disconnect the service", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"app": slug, "disconnected": fs.Arg(0)}))
	}
	PrintOK(osStdout, "%s no longer uses %s, and the key stored for it is deleted", slug, fs.Arg(0))
	return 0
}
