package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"golang.org/x/term"
)

func cmdMCP(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale mcp serve|connect|connections|approval-channels|init|capabilities|validate|test|deploy|readiness|overview|status|monitor|diagnostics|health|retirements|access|policy|tasks|doctor|tools|resources|resource-read|resource-watch|prompts|prompt-get|complete|call|task-get|task-inbox|task-wait|task-respond|task-cancel|watch|config|lock|diff [flags]", "mcp")
		return 1
	}
	switch args[0] {
	case "tool-connection":
		return cmdMCPToolConnection(args[1:])
	case "tool-grant":
		return cmdMCPToolGrant(args[1:])
	case "tool-publication":
		return cmdMCPToolPublication(args[1:])
	case "invocation-run":
		return cmdMCPInvocationRun(args[1:])
	case "connect":
		return cmdMCPConnect(args[1:])
	case "connections":
		return cmdMCPConnections(args[1:])
	case "approval-channels":
		return cmdMCPApprovalChannels(args[1:])
	case "approval-defaults":
		return cmdMCPApprovalDefaults(args[1:])
	case "serve":
		return cmdMCPServe(args[1:])
	case "init":
		return cmdMCPInit(args[1:])
	case "import":
		return cmdMCPImportOpenAPI(args[1:])
	case "capabilities":
		return cmdMCPCapabilities(args[1:])
	case "test":
		return cmdMCPSmoke(args[1:])
	case "validate":
		return cmdMCPValidate(args[1:])
	case "deploy":
		return cmdMCPDeploy(args[1:])
	case "readiness":
		return cmdMCPReadiness(args[1:])
	case "status":
		return cmdMCPStatus(args[1:])
	case "overview":
		return cmdMCPOverview(args[1:])
	case "diagnostics":
		return cmdMCPDiagnostics(args[1:])
	case "health":
		return cmdMCPConnectionHealth(args[1:])
	case "retirements":
		return cmdMCPOAuthRetirements(args[1:])
	case "monitor":
		return cmdMCPCatalogMonitor(args[1:])
	case "access":
		return cmdMCPAccess(args[1:])
	case "policy":
		return cmdMCPPolicy(args[1:])
	case "stats", "listing", "contract":
		// API monetization surfaces: shown to the accounts it is released to.
		if hiddenMonetizationVerb("mcp", args[0]) {
			printCommandValidation(os.Stderr, "unknown mcp subcommand %q\n", args[0])
			return unknownSubcommandChoices(os.Stderr, "mcp", nestedCliCommand("mcp"), args[0])
		}
		switch args[0] {
		case "stats":
			return cmdMCPStats(args[1:])
		case "contract":
			return cmdMCPContract(args[1:])
		}
		return cmdMCPListing(args[1:])
	case "credentials":
		// Consumers run the set/unset/status verbs with a consumer key and
		// no Gregale login; the seller verbs check the release themselves.
		return cmdMCPCredentials(args[1:])
	case "auth", "replay", "insights", "keys":
		// MCP gateway surfaces: shown to the accounts mcp_gateway_auth
		// releases them to.
		if !mcpGatewayForAccount() {
			printCommandValidation(os.Stderr, "unknown mcp subcommand %q\n", args[0])
			return unknownSubcommandChoices(os.Stderr, "mcp", nestedCliCommand("mcp"), args[0])
		}
		switch args[0] {
		case "auth":
			return cmdMCPAuth(args[1:])
		case "insights":
			return cmdMCPInsights(args[1:])
		case "keys":
			return cmdMCPKeys(args[1:])
		}
		return cmdMCPReplay(args[1:])
	case "tasks":
		return cmdMCPTasks(args[1:])
	case "lock":
		return cmdMCPLock(args[1:])
	case "diff":
		return cmdMCPDiff(args[1:])
	case "watch":
		return cmdMCPWatch(args[1:])
	case "resource-watch":
		return cmdMCPResourceWatch(args[1:])
	case "complete":
		return cmdMCPComplete(args[1:])
	case "task-inbox":
		return cmdMCPTaskInbox(args[1:])
	case "task-group-status":
		return cmdMCPTaskGroup("status", args[1:])
	case "task-group-stop":
		return cmdMCPTaskGroup("stop", args[1:])
	case "task-group-watch":
		return cmdMCPTaskGroup("watch", args[1:])
	case "task-group-ack":
		return cmdMCPTaskGroupAck(args[1:])
	case "task-group-submit":
		return cmdMCPTaskGroupSubmit(args[1:])
	case "task-group-review":
		return cmdMCPTaskGroup("review", args[1:])
	case "task-group-respond":
		return cmdMCPTaskGroup("respond", args[1:])
	case "doctor":
		for i, arg := range args[1:] {
			if arg == "--stack" {
				flags := append([]string{}, args[1:i+1]...)
				flags = append(flags, args[i+2:]...)
				return cmdMCPOverviewMode(flags, true)
			}
		}
		for i, arg := range args[1:] {
			if arg == "--hosting" {
				flags := append([]string{}, args[1:i+1]...)
				flags = append(flags, args[i+2:]...)
				return cmdMCPTasksReport(flags, true)
			}
		}
		return cmdMCPRemote("doctor", args[1:])
	case "tools", "resources", "resource-read", "prompts", "prompt-get", "call", "task-get", "task-wait", "task-respond", "task-cancel", "config":
		return cmdMCPRemote(args[0], args[1:])
	default:
		printCommandValidation(os.Stderr, "unknown mcp subcommand %q\n", args[0])
		return unknownSubcommandChoices(os.Stderr, "mcp", nestedCliCommand("mcp"), args[0])
	}
}

func cmdMCPInit(args []string) int {
	fs := newFlagSet("mcp-init", flag.ContinueOnError)
	dir := fs.String("path", "", "empty destination directory")
	runtime := fs.String("runtime", "node", "starter language (node, go or python)")
	fs.StringVar(runtime, "language", "node", "starter language alias (node, go or python)")
	auth := fs.String("auth", "open", "access mode: open or external-oauth")
	issuer := fs.String("issuer", "", "HTTPS OAuth issuer for private access")
	jwks := fs.String("jwks-url", "", "HTTPS signing-key URL for private access")
	resource := fs.String("resource", "", "canonical HTTPS MCP endpoint and token audience")
	scopes := fs.String("scopes", "", "comma-separated required OAuth scopes")
	authApp := unreleasedStringFlag(fs, "auth-app", "Gregale Auth app whose OAuth server issues the tokens; sets --auth external-oauth, --issuer and --jwks-url")
	tasks := fs.Bool("tasks", false, "create separate web, worker and observer projects with durable Tasks enabled")
	name := fs.String("name", "", "app slug prefix and shared task namespace (required with --tasks)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *dir == "" {
		return printErr("MCP init", errors.New("--path is required and positional arguments are not accepted"))
	}
	if *runtime != "node" && *runtime != "go" && *runtime != "python" {
		return printErr("MCP init", errors.New("--language must be node, go, or python (--runtime is an alias)"))
	}
	if *authApp != "" {
		given := map[string]bool{}
		fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
		if given["issuer"] || given["jwks-url"] || (given["auth"] && *auth != "external-oauth") {
			return printErr("MCP init", errors.New("--auth-app replaces --auth, --issuer and --jwks-url"))
		}
		resolved, required, err := mcpAuthApp(*authApp, *scopes)
		if err != nil {
			return printErr("MCP init", err)
		}
		*auth, *issuer, *jwks, *scopes = "external-oauth", resolved.Issuer, resolved.JWKSURL, required
	}
	return runMCPInit(mcpInitOptions{Path: *dir, Runtime: *runtime, AuthMode: *auth,
		Issuer: *issuer, JWKSURL: *jwks, Resource: *resource, Scopes: *scopes, Tasks: *tasks, Name: *name})
}

// mcpOpenIDScopes are the only scopes Gregale Auth's OAuth server issues.
var mcpOpenIDScopes = map[string]bool{"openid": true, "email": true, "profile": true, "phone": true}

// mcpAuthApp points a private MCP starter at a Gregale Auth app's OAuth
// server. Its tokens carry the requested MCP endpoint as their audience.
// It issues only OpenID scopes, so the starter requires openid unless the
// caller names others of those.
func mcpAuthApp(name, scopes string) (authIssuer, string, error) {
	if !api.ValidAppSlug(name) {
		return authIssuer{}, "", fmt.Errorf("invalid Auth app name %q", name)
	}
	client, err := authedClient()
	if err != nil {
		return authIssuer{}, "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	app, err := client.GetApp(ctx, name)
	if err != nil {
		return authIssuer{}, "", fmt.Errorf("find the Auth app: %w", err)
	}
	settings, err := fetchAuthSettings(ctx, app)
	if err != nil {
		return authIssuer{}, "", fmt.Errorf("read the Auth app's settings: %w", err)
	}
	if !settings.OAuth.Enabled {
		return authIssuer{}, "", fmt.Errorf("the OAuth server of %s is off; turn it on with `gregale auth config %s --oauth-server on`", name, name)
	}
	if !settings.OAuth.DynamicRegistration {
		PrintWarn(osStderr, "%s does not let clients register themselves; register each MCP client with `gregale auth oauth-clients add %s`, or turn on `--oauth-registration`", name, name)
	}
	if scopes == "" {
		scopes = "openid"
	}
	for _, scope := range strings.Split(scopes, ",") {
		if !mcpOpenIDScopes[strings.TrimSpace(scope)] {
			return authIssuer{}, "", fmt.Errorf("scope %q: Gregale Auth issues only the openid, email, profile and phone scopes", scope)
		}
	}
	issuer := settings.OAuth.Issuer
	return authIssuer{Issuer: issuer, JWKSURL: issuer + "/.well-known/jwks.json"}, scopes, nil
}

func mcpToken(env string) (string, error) {
	if env == "" {
		return "", nil
	}
	token, ok := os.LookupEnv(env)
	if !ok || token == "" {
		return "", fmt.Errorf("client token environment variable %q is empty", env)
	}
	if strings.ContainsAny(token, "\r\n") {
		return "", errors.New("MCP client token contains a newline")
	}
	return token, nil
}

func mcpArguments(inline, file string) (map[string]any, error) {
	if inline != "" && file != "" {
		return nil, errors.New("--arguments and --arguments-file are mutually exclusive")
	}
	var r io.Reader = bytes.NewBufferString(inline)
	if file != "" {
		f, err := openCustomerFile(file)
		if err != nil {
			return nil, fmt.Errorf("read MCP arguments: %w", err)
		}
		defer func() { _ = f.Close() }()
		r = f
	} else if inline == "" {
		return map[string]any{}, nil
	}
	body, err := io.ReadAll(io.LimitReader(r, (1<<20)+1))
	if err != nil {
		return nil, fmt.Errorf("read MCP arguments: %w", err)
	}
	if len(body) > 1<<20 {
		return nil, errors.New("MCP arguments exceed 1 MiB")
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var args map[string]any
	if err := d.Decode(&args); err != nil {
		return nil, fmt.Errorf("MCP arguments must be a JSON object: %w", err)
	}
	if args == nil {
		return nil, errors.New("MCP arguments must be a JSON object")
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return nil, errors.New("MCP arguments must contain one JSON object")
	}
	return args, nil
}

func mcpInputIsTerminal(input io.Reader) bool {
	f, ok := input.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func mcpInputResponses(path string) (map[string]mcphosting.InputResponse, error) {
	f, err := openCustomerFile(path)
	if err != nil {
		return nil, fmt.Errorf("open input response file: %w", err)
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return nil, fmt.Errorf("read input response file: %w", err)
	}
	if len(body) > 1<<20 {
		return nil, errors.New("input response file exceeds 1 MiB")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	var responses map[string]mcphosting.InputResponse
	if err := decoder.Decode(&responses); err != nil || responses == nil {
		return nil, errors.New("input response file must be one JSON object keyed by elicitation request ID")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, errors.New("input response file must contain one JSON object")
	}
	if len(responses) == 0 {
		return nil, errors.New("input response file must contain at least one request response")
	}
	for id, response := range responses {
		if id == "" || len(id) > 256 {
			return nil, errors.New("input response file contains an invalid request ID")
		}
		switch response.Action {
		case "accept":
			if response.Content == nil {
				return nil, fmt.Errorf("input response %q must include an object content", id)
			}
		case "decline", "cancel":
			if response.Content != nil {
				return nil, fmt.Errorf("declined input response %q must not include content", id)
			}
		default:
			return nil, fmt.Errorf("input response %q must use accept, decline or cancel", id)
		}
	}
	return responses, nil
}

func promptMCPInput(scanner *bufio.Scanner, output io.Writer, form mcphosting.InputRequest) (mcphosting.InputResponse, error) {
	schema, err := json.MarshalIndent(form.Schema, "", "  ")
	if err != nil || len(schema) > 64<<10 {
		return mcphosting.InputResponse{}, errors.New("MCP server supplied an invalid input form")
	}
	_, _ = fmt.Fprintf(output, "\nMCP server requests additional input for tool %q (server-provided text is untrusted):\n", form.Tool)
	if form.Message != "" {
		_, _ = fmt.Fprintf(output, "%s\n", mcpSafeTerminalText(form.Message))
	}
	_, _ = fmt.Fprintf(output, "Form schema:\n%s\n", schema)
	_, _ = fmt.Fprintln(output, `Enter a JSON object to accept, or type "decline" or "cancel".`)
	for attempt := 0; attempt < 3; attempt++ {
		_, _ = fmt.Fprint(output, "Input: ")
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return mcphosting.InputResponse{}, fmt.Errorf("read interactive input: %w", err)
			}
			return mcphosting.InputResponse{Action: "cancel"}, nil
		}
		line := strings.TrimSpace(scanner.Text())
		switch strings.ToLower(line) {
		case "decline":
			return mcphosting.InputResponse{Action: "decline"}, nil
		case "cancel":
			return mcphosting.InputResponse{Action: "cancel"}, nil
		}
		decoder := json.NewDecoder(strings.NewReader(line))
		decoder.UseNumber()
		var content map[string]any
		if err := decoder.Decode(&content); err == nil && content != nil {
			var extra any
			if decoder.Decode(&extra) == io.EOF {
				return mcphosting.InputResponse{Action: "accept", Content: content}, nil
			}
		}
		_, _ = fmt.Fprintln(output, "Enter one JSON object, decline, or cancel.")
	}
	return mcphosting.InputResponse{}, errors.New("interactive input must be one JSON object; no response was sent")
}

func mcpSafeTerminalText(value string) string {
	const (
		plain = iota
		escape
		csi
		stringSequence
		stringEscape
	)
	state := plain
	var safe strings.Builder
	for _, r := range value {
		switch state {
		case plain:
			switch r {
			case '\x1b':
				state = escape
				continue
			case '\u009b':
				state = csi
				continue
			}
			if r != '\n' && r != '\t' && unicode.IsControl(r) {
				continue
			}
			safe.WriteRune(r)
		case escape:
			switch r {
			case '[':
				state = csi
			case ']':
				state = stringSequence
			case 'P', '^', '_':
				state = stringSequence
			default:
				state = plain
			}
		case csi:
			if r >= 0x40 && r <= 0x7e {
				state = plain
			}
		case stringSequence:
			switch r {
			case '\a':
				state = plain
			case '\x1b':
				state = stringEscape
			}
		case stringEscape:
			switch r {
			case '\\', '\a':
				state = plain
			case '\x1b':
			default:
				state = stringSequence
			}
		}
	}
	return safe.String()
}

func mcpEndpoint(ctx context.Context, endpoint, app, path string) (string, error) {
	if endpoint != "" && app != "" {
		return "", errors.New("choose --url or --app")
	}
	if endpoint != "" {
		return endpoint, nil
	}
	if app == "" {
		return "", errors.New("--url or --app is required")
	}
	c, err := authedClient()
	if err != nil {
		return "", err
	}
	metadata, err := c.GetApp(ctx, app)
	if err != nil {
		return "", err
	}
	return (mcphosting.Config{Endpoint: path}).URL(canonicalAppURL(metadata))
}

func cmdMCPRemote(command string, args []string) int {
	fs := newFlagSet("mcp-"+command, flag.ContinueOnError)
	endpoint := fs.String("url", "", "full MCP endpoint URL")
	app := fs.String("app", "", "Gregale app slug; resolves its public URL")
	path := fs.String("endpoint", "/mcp", "endpoint path when using --app")
	tokenEnv := fs.String("token-env", "", "environment variable containing an MCP client access token")
	legacy := fs.Bool("legacy", false, "also check legacy compatibility (doctor), or use protocol 2025-11-25")
	interactive := fs.Bool("interactive", false, "answer modern MCP input forms in the terminal (call only)")
	inputResponsesFile := fs.String("input-responses-file", "", "JSON file with elicitation responses keyed by request ID (call only)")
	enableTasks := fs.Bool("tasks", false, "accept modern MCP task handles for later inspection (call only)")
	var deferFormInput, retrySubmission bool
	if command == "call" {
		fs.BoolVar(&retrySubmission, "retry-submission", false, "retry the original Task submission using an existing private receipt")
		fs.BoolVar(&deferFormInput, "defer-form-input", false, "allow a keyed Task to request forms for a later wait")
	}
	var submissionKey string
	var taskReceiptPaths []string
	if command == "call" || command == "task-get" {
		fs.Func("task-submission-key", "saved UUIDv7 for a keyed Task submission or status lookup", func(value string) error {
			if value == "" {
				return errors.New("task submission key must be a lowercase UUIDv7")
			}
			submissionKey = value
			return nil
		})
	}
	if command == "call" || command == "task-get" || command == "task-wait" || command == "task-respond" || command == "task-cancel" {
		fs.Func("task-receipt", "private Task submission receipt file (repeatable for status --metadata-only)", func(value string) error {
			if value == "" {
				return errors.New("task receipt path is required")
			}
			taskReceiptPaths = append(taskReceiptPaths, value)
			return nil
		})
	}
	waitForTask := fs.Bool("wait", false, "wait for a task result and request cancellation if this command times out (call only; implies --tasks)")
	cancelOnTimeout := fs.Bool("cancel-on-timeout", false, "request task cancellation if a resumed wait times out (task-wait only)")
	tool := fs.String("tool", "", "tool to call")
	streamTool := fs.String("stream-tool", "", "explicitly execute this tool to verify live progress (doctor)")
	inline := fs.String("arguments", "", "tool arguments as a JSON object")
	file := fs.String("arguments-file", "", "read tool arguments from a JSON file")
	name := fs.String("name", "gregale", "connection name (config)")
	uri := fs.String("uri", "", "resource URI to read (resource-read only)")
	promptName := fs.String("prompt", "", "prompt name to render (prompt-get only)")
	taskID := fs.String("task-id", "", "opaque task ID (task-get, task-wait, task-respond or task-cancel)")
	var metadataOnly, readResult bool
	var inputTemplatePath, reviewedInputPath, receiptDir string
	if command == "task-get" {
		fs.Func("receipt-dir", "list private Task receipts in one directory (with --metadata-only)", func(path string) error {
			if path == "" || receiptDir != "" {
				return errors.New("provide one directory path for --receipt-dir")
			}
			receiptDir = path
			return nil
		})
		fs.BoolVar(&metadataOnly, "metadata-only", false, "show Task metadata and next action")
		fs.BoolVar(&readResult, "read-result", false, "read a completed Task result from a private receipt")
		fs.Func("write-input-template", "write pending forms to a new private file", func(value string) error {
			if value == "" {
				return errors.New("task input template path is required")
			}
			inputTemplatePath = value
			return nil
		})
	}
	if command == "task-wait" || command == "task-respond" {
		fs.Func("reviewed-input-file", "answer forms from a reviewed private Task input template", func(value string) error {
			if value == "" {
				return errors.New("reviewed Task input file path is required")
			}
			reviewedInputPath = value
			return nil
		})
	}
	timeout := fs.Duration("timeout", 30*time.Second, "total diagnostic timeout")
	// `mcp tools <slug>` addresses the app the way the other leaves do
	// (production-us hunt #5, H5-3). A leading URL is the endpoint: it was
	// taken for an app slug and answered "no such API route" (MCP Tasks prod
	// probe 2026-11-22).
	leadingURL := ""
	if len(args) > 0 && (strings.HasPrefix(args[0], "https://") || strings.HasPrefix(args[0], "http://")) {
		leadingURL, args = args[0], args[1:]
	}
	slug, args := peelLeadingSlug(args)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		return printErr("Invalid MCP flags", fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " ")))
	}
	if leadingURL != "" {
		if *endpoint != "" && *endpoint != leadingURL {
			return printErr("Invalid MCP flags", errors.New("pass the endpoint once, as the first argument or with --url"))
		}
		*endpoint = leadingURL
	}
	if *timeout <= 0 {
		return printErr("Invalid MCP flags", errors.New("--timeout must be positive"))
	}
	if err := mergeLeadingSlug(app, slug); err != nil {
		return printErr("Invalid MCP flags", err)
	}
	if *interactive && *inputResponsesFile != "" {
		return printErr("Invalid MCP input flags", errors.New("choose either --interactive or --input-responses-file"))
	}
	inputMode := *interactive || *inputResponsesFile != ""
	if inputMode && reviewedInputPath != "" {
		return printErr("Invalid MCP input flags", errors.New("choose --reviewed-input-file, --interactive or --input-responses-file"))
	}
	inputMode = inputMode || reviewedInputPath != "" && command == "task-wait"
	if inputMode && ((command != "call" && command != "task-wait") || *legacy) {
		return printErr("Invalid MCP input flags", errors.New("interactive input is supported only for modern mcp call and mcp task-wait"))
	}
	if (*enableTasks || *waitForTask) && (command != "call" || *legacy) {
		return printErr("Invalid MCP Tasks flags", errors.New("MCP Tasks support is available only for modern mcp call"))
	}
	var taskReceiptPath string
	if len(taskReceiptPaths) > 0 {
		taskReceiptPath = taskReceiptPaths[0]
	}
	if len(taskReceiptPaths) > 1 && (command != "task-get" || !metadataOnly) {
		return printErr("Invalid MCP task flags", errors.New("repeat --task-receipt only with mcp client status --metadata-only"))
	}
	if submissionKey != "" && taskReceiptPath != "" {
		return printErr("Invalid MCP task flags", errors.New("choose --task-receipt or --task-submission-key"))
	}
	if retrySubmission && taskReceiptPath == "" {
		return printErr("Invalid MCP task flags", errors.New("--retry-submission requires --task-receipt"))
	}
	keyed := submissionKey != "" || taskReceiptPath != ""
	if receiptDir != "" && (!metadataOnly || keyed || *taskID != "") {
		return printErr("Invalid MCP task flags", errors.New("--receipt-dir requires --metadata-only and is a separate Task selector"))
	}
	if deferFormInput && !keyed {
		return printErr("Invalid MCP task flags", errors.New("--defer-form-input requires --task-receipt or --task-submission-key"))
	}
	if command == "call" && keyed && (!*enableTasks || *waitForTask || inputMode) {
		return printErr("Invalid MCP Tasks flags", errors.New("--task-receipt and --task-submission-key require a handle-only call with --tasks"))
	}
	if metadataOnly && inputTemplatePath != "" {
		return printErr("Invalid MCP task flags", errors.New("choose --metadata-only or --write-input-template"))
	}
	if readResult && taskReceiptPath == "" {
		return printErr("Invalid MCP task flags", errors.New("--read-result requires --task-receipt"))
	}
	if readResult && (metadataOnly || inputTemplatePath != "") {
		return printErr("Invalid MCP task flags", errors.New("choose --read-result, --metadata-only or --write-input-template"))
	}
	if command == "task-get" && keyed && ((!metadataOnly && !readResult && inputTemplatePath == "") || *taskID != "") {
		return printErr("Invalid MCP task flags", errors.New("keyed Task status requires --metadata-only, --read-result or --write-input-template and accepts one Task selector"))
	}
	if *cancelOnTimeout && (command != "task-wait" || *legacy) {
		return printErr("Invalid MCP task flags", errors.New("--cancel-on-timeout is supported only by modern task-wait"))
	}
	if *taskID != "" && command != "task-get" && command != "task-wait" && command != "task-respond" && command != "task-cancel" {
		return printErr("Invalid MCP task flags", errors.New("--task-id requires mcp client status, wait, respond or cancel"))
	}
	if command == "task-get" && ((*taskID == "" && !keyed && receiptDir == "") || *legacy) {
		return printErr("Invalid MCP task flags", errors.New("modern task-get requires --task-id or a keyed Task selector"))
	}
	if command == "task-wait" || command == "task-cancel" {
		hasTaskID, hasReceipt := *taskID != "", taskReceiptPath != ""
		if *legacy || hasTaskID == hasReceipt {
			return printErr("Invalid MCP task flags", fmt.Errorf("modern %s requires exactly one of --task-id or --task-receipt", command))
		}
	}
	if command == "task-respond" && (*legacy || (*taskID == "") == (taskReceiptPath == "") || reviewedInputPath == "") {
		return printErr("Invalid MCP task flags", errors.New("modern mcp client respond requires --reviewed-input-file and exactly one of --task-id or --task-receipt"))
	}
	if *interactive && (nonInteractive || !mcpInputIsTerminal(osStdin)) {
		return printErr("MCP interactive input", errors.New("--interactive requires terminal stdin; use --input-responses-file for non-interactive calls"))
	}
	responses := map[string]mcphosting.InputResponse(nil)
	if *inputResponsesFile != "" {
		var err error
		responses, err = mcpInputResponses(*inputResponsesFile)
		if err != nil {
			return printErr("MCP input responses", err)
		}
	}
	timeoutValue := *timeout
	timeoutExplicit := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			timeoutExplicit = true
		}
	})
	if (*interactive || *waitForTask || command == "task-wait") && !timeoutExplicit {
		timeoutValue = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeoutValue)
	defer cancel()
	resolved, err := mcpEndpoint(ctx, *endpoint, *app, *path)
	if err != nil {
		return printErr("MCP endpoint", err)
	}
	token, err := mcpToken(*tokenEnv)
	if err != nil {
		return printErr("MCP client token", err)
	}
	version := mcphosting.ProtocolVersion
	if *legacy && command != "doctor" {
		version = mcphosting.LegacyProtocolVersion
	}
	c, err := mcphosting.NewClient(resolved, token, version)
	if err != nil {
		return printErr("MCP endpoint", err)
	}
	c.HTTP.Timeout = timeoutValue
	if taskReceiptPath != "" && token == "" {
		return printErr("MCP Task receipt", errors.New("--task-receipt requires a client credential from --token-env"))
	}
	if (inputTemplatePath != "" || reviewedInputPath != "") && token == "" {
		return printErr("MCP Task input review", errors.New("task input review requires a client credential from --token-env"))
	}
	if receiptDir != "" {
		if token == "" {
			return printErr("MCP Task receipt directory", errors.New("--receipt-dir requires a client credential from --token-env"))
		}
		return runMCPTaskReceiptDirectoryStatus(ctx, c, receiptDir)
	}
	if len(taskReceiptPaths) > 1 {
		return runMCPTaskReceiptBatchStatus(ctx, c, taskReceiptPaths, nil)
	}
	if taskReceiptPath != "" && command != "call" {
		submissionKey, err = readMCPTaskReceipt(taskReceiptPath, c.Endpoint)
		if err != nil {
			return printErr("MCP Task receipt", err)
		}
	}
	if metadataOnly {
		return runMCPTaskMetadataStatus(ctx, c, *taskID, submissionKey)
	}
	if readResult {
		return runMCPTaskReceiptResult(ctx, c, submissionKey)
	}
	if inputTemplatePath != "" {
		return runMCPTaskInputTemplate(ctx, c, *taskID, submissionKey, inputTemplatePath)
	}
	var review mcpTaskInputReview
	if reviewedInputPath != "" {
		review, err = readMCPTaskInputReview(reviewedInputPath, c.Endpoint)
		if err != nil {
			return printErr("MCP Task input review", err)
		}
	}
	if command == "task-respond" && *taskID != "" {
		return runMCPTaskInputResponseByID(ctx, c, *taskID, review)
	}
	if reviewedInputPath != "" && review.Revision != "" {
		return printErr("MCP Task input review", errors.New("submit this template with mcp client respond --task-id"))
	}
	if command == "task-respond" {
		return runMCPTaskInputResponse(ctx, c, submissionKey, review)
	}
	if command == "task-cancel" && submissionKey != "" {
		return runMCPTaskReceiptCancel(ctx, c, submissionKey)
	}
	if command == "task-wait" && submissionKey != "" {
		recovered, exchange, err := c.GetTaskBySubmissionKey(ctx, submissionKey)
		if err != nil {
			return mcpTaskMetadataReadFailure("", exchange.HTTPStatus, err)
		}
		*taskID = recovered.TaskID
	}
	if reviewedInputPath != "" && review.TaskID != *taskID {
		return printErr("MCP Task input review", errors.New("MCP Task input review belongs to a different Task"))
	}
	arguments, err := mcpArguments(*inline, *file)
	if err != nil {
		return printErr("MCP arguments", err)
	}
	if retrySubmission {
		fingerprint, err := mcpTaskSubmissionFingerprint(*tool, arguments, deferFormInput)
		if err != nil {
			return printErr("MCP Task submission retry", err)
		}
		submissionKey, err = retryMCPTaskSubmission(taskReceiptPath, c.Endpoint, fingerprint, c.Token)
		if err != nil {
			return printErr("MCP Task submission retry", err)
		}
		taskReceiptPath = ""
	}
	var responder mcphosting.InputResponder
	if reviewedInputPath != "" {
		responder = review.respond
	} else if *interactive {
		scanner := bufio.NewScanner(osStdin)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		responder = func(_ context.Context, form mcphosting.InputRequest) (mcphosting.InputResponse, error) {
			return promptMCPInput(scanner, osStderr, form)
		}
	} else if responses != nil {
		used := make(map[string]bool, len(responses))
		responder = func(_ context.Context, form mcphosting.InputRequest) (mcphosting.InputResponse, error) {
			response, ok := responses[form.ID]
			if !ok {
				return mcphosting.InputResponse{}, fmt.Errorf("input response file has no entry for request %q", form.ID)
			}
			if used[form.ID] {
				return mcphosting.InputResponse{}, fmt.Errorf("server requested form %q again; interactive retry is required", form.ID)
			}
			used[form.ID] = true
			return response, nil
		}
	}
	if command == "resource-read" && *uri == "" {
		return printErr("MCP resource read", errors.New("--uri is required"))
	}
	if command == "prompt-get" && *promptName == "" {
		return printErr("MCP prompt get", errors.New("--prompt is required"))
	}
	options := mcphosting.CallOptions{
		Responder: responder, EnableTasks: *enableTasks || *waitForTask, WaitForTask: *waitForTask,
		CancelOnTimeout: *waitForTask, TaskSubmissionKey: submissionKey, DeferFormInput: deferFormInput,
	}
	return runMCPRemoteWithOptions(ctx, command, c, *legacy, *tool, *streamTool, *name, *uri, *promptName, *taskID, arguments, options, *cancelOnTimeout, taskReceiptPath)
}

func runMCPRemoteWithOptions(ctx context.Context, command string, c *mcphosting.Client, legacy bool, tool, streamTool, name, uri, promptName, taskID string, args map[string]any, options mcphosting.CallOptions, cancelOnTimeout bool, taskReceiptPath string) int {
	if command == "config" {
		return jsonOut(writeJSON(mcphosting.ConnectionConfig(name, c.Endpoint)))
	}
	if command == "doctor" {
		report := mcphosting.Doctor(ctx, c, legacy, streamTool, args)
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
		if !report.OK {
			return 1
		}
		return 0
	}
	if err := c.Initialize(ctx); err != nil {
		return printErr("MCP initialize", err)
	}
	switch command {
	case "resources":
		// A server that does not implement a list method offers none of that
		// kind: report an empty catalog rather than an error (production-us
		// hunt #4: a tools-only server answered "MCP endpoint returned HTTP 404").
		resources, err := c.Resources(ctx)
		if err != nil && !mcphosting.IsMethodNotFound(err) {
			return printErr("MCP resource discovery", err)
		}
		templates, err := c.ResourceTemplates(ctx)
		if err != nil && !mcphosting.IsMethodNotFound(err) {
			return printErr("MCP resource template discovery", err)
		}
		if resources == nil {
			resources = []mcphosting.Resource{}
		}
		if templates == nil {
			templates = []mcphosting.ResourceTemplate{}
		}
		return jsonOut(writeJSON(map[string]any{"resources": resources, "resource_templates": templates}))
	case "resource-read":
		x, err := c.ReadResource(ctx, uri)
		if err != nil {
			return printErr("MCP resource read", err)
		}
		return jsonOut(writeJSON(x))
	case "prompts":
		prompts, _, err := c.Prompts(ctx)
		if err != nil && !mcphosting.IsMethodNotFound(err) {
			return printErr("MCP prompt discovery", err)
		}
		if prompts == nil {
			prompts = []mcphosting.Prompt{}
		}
		return jsonOut(writeJSON(map[string]any{"prompts": prompts}))
	case "prompt-get":
		promptArgs := make(map[string]string, len(args))
		for key, value := range args {
			text, ok := value.(string)
			if !ok {
				return printErr("MCP prompt arguments", fmt.Errorf("argument %q must be a string", key))
			}
			promptArgs[key] = text
		}
		x, err := c.GetPrompt(ctx, promptName, promptArgs)
		if err != nil {
			return printErr("MCP prompt get", err)
		}
		return jsonOut(writeJSON(x))
	case "task-get":
		task, _, err := c.GetTask(ctx, taskID)
		if err != nil {
			return printErr("MCP task get", err)
		}
		return jsonOut(writeJSON(task))
	case "task-wait":
		task, err := c.WaitTask(ctx, taskID, mcphosting.CallOptions{
			Responder: options.Responder, CancelOnTimeout: cancelOnTimeout,
			OnTask: func(task mcphosting.Task) {
				_, _ = fmt.Fprintf(osStderr, "MCP task status: %s\n", task.Status)
			},
		})
		var update *mcphosting.TaskInputUpdateUnconfirmedError
		if errors.As(err, &update) {
			return mcpTaskInputUpdateStatus(update)
		}
		if errors.Is(err, errMCPTaskInputReviewMismatch) {
			return printErr("MCP Task input review", err)
		}
		if task.TaskID != "" {
			if code := jsonOut(writeJSON(task)); code != 0 {
				return code
			}
		}
		if err != nil {
			return printErr("MCP task wait", err)
		}
		return 0
	case "task-cancel":
		if _, err := c.CancelTask(ctx, taskID); err != nil {
			return printErr("MCP task cancel", err)
		}
		return mcpTaskCancellationRequested(taskID)
	}
	tools, discovery, err := c.Tools(ctx)
	if err != nil {
		return printErr("MCP tool discovery", err)
	}
	if command == "tools" {
		result := map[string]any{"tools": tools}
		if len(discovery.RejectedTools) != 0 {
			result["rejected_tools"] = discovery.RejectedTools
		}
		return jsonOut(writeJSON(result))
	}
	if tool == "" {
		return printErr("MCP call", errors.New("--tool is required"))
	}
	for _, candidate := range tools {
		if candidate.Name != tool {
			continue
		}
		if taskReceiptPath != "" {
			fingerprint, err := mcpTaskSubmissionFingerprint(candidate.Name, args, options.DeferFormInput)
			if err != nil {
				return printErr("Save MCP Task receipt", err)
			}
			options.TaskSubmissionKey, err = createMCPTaskReceipt(taskReceiptPath, c.Endpoint, fingerprint, c.Token)
			if err != nil {
				return printErr("Save MCP Task receipt", err)
			}
		}
		options.Progress = true
		options.OnTask = func(task mcphosting.Task) {
			_, _ = fmt.Fprintf(osStderr, "MCP task status: %s\n", task.Status)
		}
		x, err := c.CallWithOptions(ctx, candidate, args, options)
		var update *mcphosting.TaskInputUpdateUnconfirmedError
		if errors.As(err, &update) {
			return mcpTaskInputUpdateStatus(update)
		}
		if x.Result != nil {
			if code := jsonOut(writeJSON(x)); code != 0 {
				return code
			}
		}
		if err != nil {
			return printErr("MCP tool call", err)
		}
		return 0
	}
	return printErr("MCP call", fmt.Errorf("tool %q is not in the server's discovered contract", tool))
}

type mcpDeployOptions struct {
	publicationID                              string
	smokeFixtures                              string
	allowToolExecution                         bool
	checkBehavior                              bool
	platformBehavior                           *api.MCPDeployBehaviorSpec
	path, slug, profile, tokenEnv, secretsFile string
	releasePolicy, idempotencyKey              string
	validateEndpoint                           string
	accessAudit, accessAuditAlgorithms         string
	mcpTaskMigrationOverride                   bool
	allowBreaking                              bool
	acceptScanFindings                         bool
	acceptBehaviorChange                       bool
	breakingReason                             string
	// onCandidateQueued sees every candidate deployment this command queues
	// (the discovery one and the catalog-pinned one).
	onCandidateQueued    func(api.DeploymentResponse)
	timeout              int
	expectedServing      *string
	expectedAppID        string
	requireCatalogPin    bool
	requireReviewedTools bool
	replay               bool
}

// overrideKinds are the tool contract override kinds the deploy records for
// each candidate it queues.
func (o mcpDeployOptions) overrideKinds() []string {
	var kinds []string
	if o.allowBreaking {
		kinds = append(kinds, api.MCPContractOverrideKindContract)
	}
	if o.acceptScanFindings {
		kinds = append(kinds, api.MCPContractOverrideKindToolScan)
	}
	if o.acceptBehaviorChange {
		kinds = append(kinds, api.MCPContractOverrideKindBehavior)
	}
	return kinds
}

func cmdMCPDeploy(args []string) int {
	fs := newFlagSet("mcp-deploy", flag.ContinueOnError)
	var o mcpDeployOptions
	fs.StringVar(&o.path, "path", ".", "source directory; uploads the current worktree")
	fs.StringVar(&o.slug, "name", "", "app slug")
	resourceSizeFlag(fs, &o.profile, "app resource size")
	fs.StringVar(&o.tokenEnv, "token-env", "", "MCP client token for post-deployment verification")
	fs.StringVar(&o.publicationID, "publication-id", "", "native private publication whose candidate tests require owner approval")
	fs.StringVar(&o.secretsFile, "secrets-file", "", "sealed app secrets configured before deployment")
	fs.StringVar(&o.smokeFixtures, "fixtures", "", "run reviewed MCP smoke fixtures against the candidate before promotion")
	fs.BoolVar(&o.allowToolExecution, "allow-tool-execution", false, "execute reviewed tool fixtures once; requires --fixtures")
	fs.BoolVar(&o.checkBehavior, "check-behavior", false, "run read-only gregale-mcp.tests.json checks on the zero-traffic candidate before promotion")
	fs.StringVar(&o.validateEndpoint, "validate-url", "", "require a local MCP endpoint to pass compatibility before uploading source")
	fs.StringVar(&o.releasePolicy, "release-policy", "", "role-specific catalog baselines to verify before promotion")
	fs.StringVar(&o.accessAudit, "access-audit", "", "optional stored-policy promotion gate: gateway or guest-only")
	fs.StringVar(&o.accessAuditAlgorithms, "access-audit-algorithms", "", "reviewed gateway algorithms (default RS256,ES256; requires --access-audit)")
	fs.BoolVar(&o.mcpTaskMigrationOverride, "mcp-task-migration-override", false, "allow this deployment to replace incompatible MCP task workers once")
	fs.BoolVar(&o.allowBreaking, "allow-breaking", false, "let this deploy break the listing's tool contract; records an audited override (needs --reason)")
	fs.BoolVar(&o.acceptScanFindings, "accept-scan-findings", false, "ship despite unreviewed high-severity tool safety scan findings; records an audited override (needs --reason)")
	fs.BoolVar(&o.acceptBehaviorChange, "accept-behavior-change", false, "ship despite failed listing behavior checks; records an audited override (needs --reason)")
	fs.StringVar(&o.breakingReason, "reason", "", "why paying customers' tools may break, the flagged tool text is safe or results may change (with --allow-breaking, --accept-scan-findings or --accept-behavior-change)")
	fs.IntVar(&o.timeout, "timeout", 1200, "deployment and verification wait timeout in seconds")
	// A failed submission's recovery hint tells the user to retry with this
	// flag; without it the documented retry was an unknown-flag error
	// (hunt #9 H9-63).
	fs.StringVar(&o.idempotencyKey, "idempotency-key", "", "retry identity printed by a failed submission")
	fs.Func("expected-serving-deployment", "require this reviewed serving deployment before promotion; empty requires no serving release", func(value string) error { o.expectedServing = &value; return nil })
	fs.StringVar(&o.expectedAppID, "expected-app-id", "", "require this reviewed immutable app identity before promotion")
	fs.BoolVar(&o.requireCatalogPin, "require-catalog-pin", false, "refuse promotion when the candidate cannot provide a catalog integrity pin")
	fs.BoolVar(&o.requireReviewedTools, "require-reviewed-tools", false, "require discovered tools to exactly match configured tool_scopes before fixtures and promotion")
	fs.BoolVar(&o.replay, "replay", false, "preview: compare the candidate with the serving deployment and refuse promotion on a breaking catalog change or a new error")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || o.slug == "" || o.timeout <= 0 || o.timeout > int((24*time.Hour)/time.Second) {
		return printErr("Invalid MCP deploy", errors.New("--name and a --timeout from 1s to 24h are required"))
	}
	if (o.allowBreaking || o.acceptScanFindings || o.acceptBehaviorChange) != (strings.TrimSpace(o.breakingReason) != "") {
		return printErr("Invalid MCP deploy", errors.New("--allow-breaking, --accept-scan-findings or --accept-behavior-change and --reason go together: say why paying customers' tools may break, the flagged tool text is safe or results may change"))
	}
	return runMCPDeploy(o)
}

func runMCPDeploy(o mcpDeployOptions) int {
	smoke, err := loadMCPSmokeGate(o.smokeFixtures, o.allowToolExecution)
	if err != nil {
		return printErr("MCP smoke fixtures", err)
	}
	if o.replay && o.publicationID != "" {
		return printErr("MCP replay", errors.New("--replay does not apply to a private publication; its candidate is verified by owner-approved platform tests"))
	}
	if smoke, err = withMCPReplayGate(smoke, o.replay); err != nil {
		return printErr("MCP replay", err)
	}
	dir, err := filepath.Abs(o.path)
	if err != nil {
		return printErr("MCP source", err)
	}
	cfg, err := mcphosting.Load(dir)
	if err != nil {
		return printErr("MCP configuration", err)
	}
	behavior, err := loadMCPDeployBehaviorGate(dir, cfg, o)
	if err != nil {
		return printErr("MCP deploy behavior checks", err)
	}
	if behavior != nil {
		if smoke == nil {
			smoke = &mcpSmokeGate{}
		}
		smoke.behavior = behavior
		o.platformBehavior = &behavior.spec
	}
	if o.requireReviewedTools && len(cfg.Auth.ToolScopes) == 0 {
		return printErr("MCP review", errors.New("--require-reviewed-tools requires an explicit tool_scopes allowlist"))
	}
	if err := validateMCPDeploySecretsFile(o.secretsFile); err != nil {
		return printErr("MCP catalog pin", err)
	}
	if err := validatePrivatePublicationOptions(o, cfg, smoke); err != nil {
		return printErr("MCP private publication", err)
	}
	token, err := mcpToken(o.tokenEnv)
	if err != nil {
		return printErr("MCP client token", err)
	}
	if cfg.Auth.Mode != mcphosting.AuthOpen && token == "" && o.publicationID == "" {
		return printErr("MCP verification", fmt.Errorf("%s deploy requires --token-env with a %s for verification", cfg.Auth.Mode, mcpVerificationCredential(cfg.Auth.Mode)))
	}
	if o.replay && cfg.Auth.Mode != mcphosting.AuthOpen && token == "" {
		return printErr("MCP replay", fmt.Errorf("--replay on a %s server requires --token-env with a %s for both deployments", cfg.Auth.Mode, mcpVerificationCredential(cfg.Auth.Mode)))
	}
	if o.validateEndpoint != "" {
		report, validationErr := validateMCPEndpoint(context.Background(), o.validateEndpoint, token, mcphosting.ProtocolVersion, 30*time.Second)
		if validationErr != nil {
			return printErr("MCP compatibility gate", validationErr)
		}
		if !report.OK {
			_ = writeJSONStdout(report)
			return printErr("MCP compatibility gate", errors.New("validation failed before source upload"))
		}
	}
	roles, err := loadMCPReleasePolicy(o.releasePolicy)
	if err != nil {
		return printErr("MCP release policy", err)
	}
	audit, err := newMCPAccessAuditOptions(o.accessAudit, o.accessAuditAlgorithms)
	if err != nil {
		return printErr("MCP access audit options", err)
	}
	if audit != nil && !mcpAuthorizationChecksPassed(mcpAccessSourceChecks(cfg, roles)) {
		return printErr("MCP access audit source", errors.New("reviewed source and role declarations are inconsistent; inspect with mcp access audit"))
	}
	c, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	account, err := c.Whoami(ctx)
	if err != nil {
		return printErr("MCP plan check", err)
	}
	if !api.Plan(account.Plan).StreamingEnabled() {
		return printErr("MCP streaming unavailable", errors.New("the stateless MCP hosting profile requires a plan that supports streaming"))
	}
	if err := precheckMCPServingIngress(ctx, c, o.slug); err != nil {
		return printErr("MCP candidate", err)
	}
	if err := requireMCPGatewayPolicy(ctx, c, o.slug, cfg); err != nil {
		return printErr("MCP gateway policy", err)
	}
	if kinds := o.overrideKinds(); len(kinds) > 0 {
		if o.onCandidateQueued, err = mcpDeployOverrides(ctx, c, o.slug, o.breakingReason, kinds); err != nil {
			return printErr("MCP tool contract override", err)
		}
	}
	if !jsonOutput {
		PrintProgress(osStdout, "Deploying stateless MCP (%s client access)", cfg.Auth.Mode)
	}
	deployArgs := mcpDeployArgs(o, dir, true)
	// Preserve the existing ingress gate until the new app passes readiness.
	var candidate api.DeploymentResponse
	code := quietMCPDeploy(ctx, deployArgs, deployExecution{mcpDeployBehavior: o.platformBehavior, onQueued: func(dep api.DeploymentResponse) {
		candidate = dep
		if o.onCandidateQueued != nil {
			o.onCandidateQueued(dep)
		}
	}})
	if code != 0 {
		if behavior != nil && candidate.ID != "" {
			return reportMCPBehaviorSubmissionFailure(ctx, c, behavior, candidate.ID, code)
		}
		return code
	}
	discoveryID := candidate.ID
	var pinReceipt *mcpCatalogPinReceipt
	candidate, pinnedDigest, err := pinMCPCandidateRevision(ctx, c, o, dir, cfg, candidate)
	if err != nil {
		if behavior != nil && candidate.ID != "" {
			return reportMCPBehaviorSubmissionFailure(ctx, c, behavior, candidate.ID, 1)
		}
		return printErr("MCP catalog pin", err)
	}
	if pinnedDigest != "" {
		pinReceipt = &mcpCatalogPinReceipt{DiscoveryDeploymentID: discoveryID, SHA256: pinnedDigest}
	}
	if o.requireCatalogPin && pinReceipt == nil {
		return printErr("MCP catalog pin", errors.New("candidate does not support the required catalog integrity pin; no promotion performed"))
	}
	if pinReceipt == nil && (o.expectedServing != nil || o.expectedAppID != "" || o.requireReviewedTools) {
		pinReceipt = &mcpCatalogPinReceipt{}
	}
	if pinReceipt != nil {
		pinReceipt.expectedServing, pinReceipt.expectedAppID = o.expectedServing, o.expectedAppID
		pinReceipt.requireReviewedTools = o.requireReviewedTools
	}
	verificationCtx, cancel := context.WithTimeout(ctx, time.Duration(o.timeout)*time.Second)
	defer cancel()
	if o.publicationID != "" {
		code = finishPrivateMCPDeploy(verificationCtx, c, o, cfg, candidate.ID, pinReceipt)
		if code == 0 {
			syncExternalOAuthGatewayPolicy(ctx, c, o.path, o.slug, cfg, token, audit)
		}
		return code
	}
	return finishMCPDeployWithSmoke(verificationCtx, c, o.path, o.slug, candidate.ID, cfg, token, roles, audit, smoke, pinReceipt)
}

func validateMCPDeploySecretsFile(path string) error {
	if path == "" {
		return nil
	}
	pairs, err := readSecretsFile(path)
	if err != nil {
		return err
	}
	for _, pair := range pairs {
		if pair.Key == "MCP_CATALOG_EXPECTED_SHA256" {
			return errors.New("remove MCP_CATALOG_EXPECTED_SHA256 from --secrets-file; mcp deploy pins it on the candidate revision")
		}
	}
	return nil
}

func mcpDeployArgs(o mcpDeployOptions, dir string, secretsRequested ...bool) []string {
	includeSecrets := len(secretsRequested) == 0 || secretsRequested[0]
	args := []string{"--path", dir, "--source=worktree", "--name", o.slug, "--app", "--wait", "--no-traffic", "--timeout", strconv.Itoa(o.timeout)}
	if o.idempotencyKey != "" {
		args = append(args, "--idempotency-key", o.idempotencyKey)
	}
	if o.mcpTaskMigrationOverride {
		args = append(args, "--mcp-task-migration-override")
	}
	if o.profile != "" {
		args = append(args, "--size", o.profile)
	}
	if includeSecrets && o.secretsFile != "" {
		args = append(args, "--secrets-file", o.secretsFile)
	}
	return args
}

func pinMCPCandidateRevision(ctx context.Context, c *Client, o mcpDeployOptions, dir string, cfg mcphosting.Config, candidate api.DeploymentResponse) (api.DeploymentResponse, string, error) {
	return pinMCPCandidateRevisionWithSubmit(ctx, c, o, dir, cfg, candidate, func(args []string, env map[string]string) (api.DeploymentResponse, error) {
		var pinned api.DeploymentResponse
		code := quietMCPDeploy(ctx, args, deployExecution{
			mcpDeployBehavior: o.platformBehavior,
			onQueued: func(dep api.DeploymentResponse) {
				pinned = dep
				if o.onCandidateQueued != nil {
					o.onCandidateQueued(dep)
				}
			}, overrideEnv: env,
		})
		if code != 0 {
			return pinned, fmt.Errorf("catalog-pinned candidate deployment failed with exit code %d", code)
		}
		return pinned, nil
	})
}

func pinMCPCandidateRevisionWithSubmit(ctx context.Context, c *Client, o mcpDeployOptions, dir string, cfg mcphosting.Config, candidate api.DeploymentResponse, submit func([]string, map[string]string) (api.DeploymentResponse, error)) (api.DeploymentResponse, string, error) {
	preview, err := mcpCandidatePreview(ctx, c, candidate.ID, cfg)
	if err != nil {
		return api.DeploymentResponse{}, "", err
	}
	health := probeMCPCatalogHealth(ctx, preview, 5*time.Second)
	if health.EdgeAnswered && !health.Supported {
		// The gateway answers an app's health path itself, so the public
		// probe never reaches the server's catalog digest; --require-catalog-pin
		// then refused every first deploy. Read it from a replica instead.
		health = probeMCPCatalogReplicaForPin(ctx, c, o.slug, candidate.ID, preview, health)
	}
	digest, err := mcpCatalogDigestForPin(health)
	if err != nil {
		return api.DeploymentResponse{}, "", err
	}
	if digest == "" {
		return candidate, "", nil
	}

	pinnedOptions := o
	pinnedOptions.idempotencyKey = deployOperationIdempotencyKey(o.idempotencyKey, "mcp-catalog-pin")
	pinned, err := submit(mcpDeployArgs(pinnedOptions, dir, false), map[string]string{"MCP_CATALOG_EXPECTED_SHA256": digest})
	if err != nil {
		return api.DeploymentResponse{}, "", err
	}
	if pinned.ID == "" {
		return api.DeploymentResponse{}, "", errors.New("catalog-pinned deployment completed without a deployment id")
	}
	if pinned.ID == candidate.ID {
		return api.DeploymentResponse{}, "", errors.New("catalog-pinned deployment replayed the unpinned discovery revision")
	}
	confirmed, err := c.GetDeployment(ctx, pinned.ID)
	if err != nil {
		return api.DeploymentResponse{}, "", fmt.Errorf("confirm candidate catalog pin: %w", err)
	}
	if !slices.Contains(confirmed.OverrideEnvKeys, "MCP_CATALOG_EXPECTED_SHA256") {
		return api.DeploymentResponse{}, "", errors.New("candidate deployment is missing its catalog pin override")
	}
	return pinned, digest, nil
}

func quietMCPDeploy(ctx context.Context, args []string, execution deployExecution) int {
	old := osStdout
	osStdout = io.Discard
	defer func() { osStdout = old }()
	return cmdDeployTarballToExisting(ctx, args, false, execution)
}

func quietMCPDeployContext(ctx context.Context, args []string, executions ...deployExecution) int {
	var execution deployExecution
	if len(executions) > 0 {
		execution = executions[0]
	}
	return quietMCPDeploy(ctx, args, execution)
}
