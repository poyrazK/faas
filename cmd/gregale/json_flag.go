package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/whycopy"
)

// jsonOutput is set by run() from --json or FAAS_JSON=1; read by
// every command's printer (and by printErr) to switch from human
// to machine rendering. Default false so the human output is
// unchanged when neither signal is present.
//
// Issue #64 D1: every command accepts --json; scripts and agents
// depend on the stable shape (UX §3.2 "agents depend on it").
//
// Deliberately non-JSON commands (the rationale lives here; the
// audit allow-list mirror in nonJSONAllowList in json_parity_test.go
// must move with these). When a new command legitimately emits
// no body, add it here AND to nonJSONAllowList — the audit test
// fails CI otherwise.
//
//   - cmdCompletion                    — shell scripts/values are text;
//     interactive installation rejects JSON
//   - cmdMenu                          — terminal-only action launcher;
//     rejects JSON and delegates to existing guided commands
//   - cmdLogin (commands.go)             — interactive paste-code prompt
//   - cmdLogout (commands.go)            — emits a small status object
//   - cmdInit / runCmdInit* (commands_init.go) — successful scaffolding
//     emits a machine-readable receipt; --list has a machine-readable
//     template slice. The optional --deploy composite emits one receipt.
//   - cmdBackup / cmdBackupUnsealRclone  — operator fs writes; no body
//   - cmdMfa enroll                      — QR PNG is written to disk
//     (JSON shape is the path)
//   - cmdMfa (confirm/verify/recover/disable) — write-only no-body
//   - cmdHostAge init/rotate/status/prune — operator fs writes
//   - cmdPKI init/status/rotate          — operator fs writes
//   - cmdSignKeys init/rotate/status     — operator fs writes
//   - cmdTrustedPublishers add/remove/list — operator fs writes
//   - cmdOverageCap (set/clear)          — side-effect only
//   - cmdApp --concurrency fast path     — explicitly rejects --json
//     (commands2.go)
var jsonOutput bool

// newFlagSet gives every leaf parser the same machine-readable failure path.
// flag.FlagSet writes parse errors before returning them, so callers cannot
// reliably translate those errors after Parse. This writer emits the first
// diagnostic as one Problem object and discards FlagSet's follow-on usage
// fragments; human mode retains the standard flag package output.
func newFlagSet(name string, handling flag.ErrorHandling, output ...io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, handling)
	var writer io.Writer = os.Stderr
	if len(output) > 0 {
		writer = output[0]
	}
	setFlagOutput(fs, writer)
	return fs
}

// parseInterspersed parses args with flags allowed before, between, and after
// positionals; the standard flag package stops at the first positional, so
// `gregale x <id> --flag v` would otherwise be a usage error. Whether a flag
// takes a value comes from fs itself, so a bool flag never swallows the
// positional that follows it. Positionals keep their order and are returned
// through fs.Args(); everything after a literal "--" stays positional.
func parseInterspersed(fs *flag.FlagSet, args []string) error {
	flags := make([]string, 0, len(args))
	positionals := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i] //nolint:gosec // G602: i starts at zero and the loop condition bounds it by len(args).
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if len(arg) < 2 || arg[0] != '-' {
			positionals = append(positionals, arg)
			continue
		}
		flags = append(flags, arg)
		name := strings.TrimLeft(arg, "-")
		if strings.Contains(name, "=") {
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			continue
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			flags = append(flags, args[i+1])
			i++
		}
	}
	return fs.Parse(append(append(flags, "--"), positionals...))
}

// rejectUnexpectedFlagArgs closes the standard flag package's permissive
// trailing-token behavior for flag-only leaves. Call it immediately after a
// successful Parse and before authentication or any API request.
func rejectUnexpectedFlagArgs(fs *flag.FlagSet) bool {
	if fs.NArg() == 0 {
		return false
	}
	name := flagSetCommandName(fs.Name())
	topic := name
	if fields := strings.Fields(topic); len(fields) > 0 {
		topic = fields[0]
	}
	rejectArgumentCount(name, "usage: gregale "+name+" [flags]; unexpected positional argument(s): "+strings.Join(fs.Args(), " "), topic, fs.NArg(), 0, 0)
	// A command with verbs (`dev`, `test`) parses its own flags when the
	// first word is none of them; that word is a mistyped verb, so name them
	// (Hunt 14 H14-64).
	if fields := strings.Fields(name); len(fields) > 0 {
		if command := nestedCliCommand(fields[0], fields[1:]...); len(command.Subcommands) > 0 {
			_ = unknownSubcommandChoices(osStderr, name, command, fs.Arg(0))
		}
	}
	return true
}

// sourceDirPositional reports the lone positional that names an existing
// directory: `deploy ./my-app` and `dev ./my-app` mean --path.
func sourceDirPositional(fs *flag.FlagSet) (string, bool) {
	if fs.NArg() != 1 {
		return "", false
	}
	return fs.Arg(0), isDirectory(fs.Arg(0))
}

// explicitBoolFlag reports whether one of the named boolean flags was passed.
func explicitBoolFlag(fs *flag.FlagSet, names ...string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		b, ok := f.Value.(interface{ IsBoolFlag() bool })
		set = set || ok && b.IsBoolFlag() && slices.Contains(names, f.Name)
	})
	return set
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// acceptSourceDirArgument takes the source directory of a command with --path
// as its first argument too, like `start ./my-app`, and parses the flags after
// it. It leaves fs alone when the argument is not a directory or a flag already
// names the source, so the caller's refusal still answers those.
func acceptSourceDirArgument(fs *flag.FlagSet) error {
	if fs.NArg() == 0 {
		return nil
	}
	sourceNamed := false
	fs.Visit(func(f *flag.Flag) {
		sourceNamed = sourceNamed || sourceFlags[f.Name]
	})
	dir, rest := fs.Arg(0), fs.Args()[1:]
	// `deploy --app my-app` means the app, as on other commands; the caller
	// says so. Only a path (`./my-app`) is a source there.
	if afterShape := explicitBoolFlag(fs, "app", "function", "project"); afterShape && !strings.ContainsAny(dir, `/\.`) {
		return nil
	}
	if sourceNamed || !isDirectory(dir) {
		return nil
	}
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		return nil
	}
	if err := fs.Set("path", dir); err != nil {
		return err
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	// A source named after the directory would silently replace it.
	named := ""
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "path" && f.Value.String() != dir || f.Name != "path" && sourceFlags[f.Name] {
			named = f.Name
		}
	})
	if named != "" {
		err := fmt.Errorf("the source is named twice: %s and --%s; keep one", dir, named)
		_ = printErr("Invalid arguments", err)
		return err
	}
	return nil
}

// sourceFlags name what a deploy ships.
var sourceFlags = map[string]bool{"path": true, "image": true, "tarball": true, "template": true, "repo": true}

// flagSetCommandName turns a hyphenated flag-set name such as
// "workflows-list" into the command a customer types ("workflows list").
// Hyphens inside a real command name ("wake-timeline", "edge-rules") stay:
// only a split where the prefix is a manifest command and the rest is one
// of its subcommands is rewritten (hunt #10, H10-123).
func flagSetCommandName(name string) string {
	if strings.Contains(name, " ") {
		return name
	}
	parts := strings.Split(name, "-")
	for i := len(parts) - 1; i > 0; i-- {
		cmd, ok := lookupCliCommand(strings.Join(parts[:i], "-"))
		if !ok {
			continue
		}
		sub := strings.Join(parts[i:], "-")
		for _, s := range cmd.Subcommands {
			if s.Name == sub || slices.Contains(s.Aliases, sub) {
				return cmd.Name + " " + s.Name
			}
		}
	}
	return name
}

func setFlagOutput(fs *flag.FlagSet, human io.Writer) {
	if jsonOutput && !jsonUsageHelp {
		fs.SetOutput(&jsonFlagErrorWriter{name: fs.Name(), dst: human, flags: fs})
		return
	}
	fs.SetOutput(&humanFlagErrorWriter{name: fs.Name(), dst: human, flags: fs})
	if jsonUsageHelp {
		fs.Usage = func() { printFlagSetHelp(osStdout, fs) }
	}
}

// flagHelpPrinted records that a verb the help manifest does not describe
// answered --help from its own parser. The parse "error" that carried the
// request is then silent, and run reports success.
var flagHelpPrinted bool

// helpRequestPath is the command the user typed before its first flag, for
// naming a verb whose FlagSet name is internal.
var helpRequestPath string

func printFlagSetHelp(w io.Writer, fs *flag.FlagSet) {
	if flagHelpPrinted {
		return
	}
	flagHelpPrinted = true
	path := helpRequestPath
	if path == "" {
		path = flagSetCommandName(fs.Name())
	}
	_, _ = fmt.Fprintf(w, "Flags for gregale %s:\n", path)
	fs.VisitAll(func(f *flag.Flag) {
		if isUnreleasedFlag(f) {
			return
		}
		label := "--" + f.Name
		value, usage := flag.UnquoteUsage(f)
		if canonical, ok := cliTreeCanonicalFlag(strings.Fields(path), f.Name); ok {
			label, usage = "--"+canonical, usage+" (also --"+f.Name+")"
		}
		switch value {
		case "":
		case "string":
			label += " <VALUE>"
		case "int", "int64", "uint", "uint64", "float":
			label += " <N>"
		default:
			label += " <" + strings.ToUpper(value) + ">"
		}
		printHelpEntry(w, label, usage)
	})
	_, _ = fmt.Fprintf(w, "\nDocs: %s\n", cliDocsURL)
}

// invokedCommandPath is the public command path of the current run(), for
// example "invocations list". FlagSet names are internal ("usage-list",
// "jobs-list"), so flag errors must not print them as a command to run.
var invokedCommandPath string

// publicCommandPath resolves the manifest command and verb the user typed.
func publicCommandPath(args []string) string {
	if len(args) == 0 {
		return ""
	}
	command, ok := lookupCliCommand(args[0])
	if !ok {
		return args[0]
	}
	path := command.Name
	if len(args) < 2 {
		return path
	}
	sub, ok := findCliSubcommand(command.Subcommands, args[1])
	if command.SubcommandsAfterPositionals {
		// `app scale X --max 3` and `app X scale --max 3` both reach
		// `app scale`; reporting just "app" sent an unknown flag to
		// 'gregale app --help' (prod hunt r59).
		if !ok && len(args) > 2 && !strings.HasPrefix(args[1], "-") {
			sub, ok = findCliSubcommand(command.Subcommands, args[2])
		}
		if ok {
			return path + " " + sub.Name
		}
		return path
	}
	if !ok {
		return path
	}
	path += " " + sub.Name
	if len(args) > 2 {
		if leaf, ok := findCliSubcommand(sub.Subcommands, args[2]); ok {
			path += " " + leaf.Name
		}
	}
	return path
}

// flagDiagnosticDash matches the single-dash flag names the flag package
// prints ("-app"); the CLI documents and accepts double-dash flags.
// A digit after the dash is a negative number the flag package read as a
// flag: `flag rollout set … -5` said "unknown flag --5" (prod 2026-11-19).
var flagDiagnosticDash = regexp.MustCompile(`(^|flag |for |defined: |argument: )-([A-Za-z])`)

// unreleasedFlagDiagnostic matches the parse error of an Auth flag the
// account cannot use (errUnreleasedFlag, unreleased.go).
var unreleasedFlagDiagnostic = regexp.MustCompile(`^invalid value ".*" for flag (--[A-Za-z0-9-]+): unreleased flag\s*$`)

// normalizeFlagDiagnostic rewrites a flag package parse error in the CLI's
// own spelling, e.g. "flag provided but not defined: -app" becomes
// "unknown flag --app".
func normalizeFlagDiagnostic(message string) string {
	message = flagDiagnosticDash.ReplaceAllString(message, "${1}--${2}")
	if m := unreleasedFlagDiagnostic.FindStringSubmatch(message); m != nil {
		return "unknown flag " + m[1]
	}
	if rest, ok := strings.CutPrefix(message, "flag provided but not defined: "); ok {
		if len(rest) > 1 && rest[0] == '-' && rest[1] >= '0' && rest[1] <= '9' {
			return "unknown flag " + rest + " (a negative number is read as a flag)"
		}
		return "unknown flag " + rest
	}
	if rest, ok := strings.CutPrefix(message, "flag needs an argument: "); ok {
		return "flag " + rest + " needs a value"
	}
	return message
}

// humanFlagErrorWriter turns a flag parse failure into one diagnostic plus
// a pointer to the command's help. production-us hunt #4: 30 leaves dumped
// the flag package's raw output instead, with single-dash flag names, every
// default, and internal FlagSet names ("Usage of usage-list:"). Usage text a
// leaf prints itself still passes through; only the generic "Usage of"
// header and PrintDefaults lines are dropped.
type humanFlagErrorWriter struct {
	name  string
	dst   io.Writer
	wrote bool
	flags *flag.FlagSet
}

func (w *humanFlagErrorWriter) Write(p []byte) (int, error) {
	text := string(p)
	if strings.TrimSpace(text) == "" {
		return len(p), nil
	}
	if !w.wrote {
		w.wrote = true
		path := flagDiagnosticPath(w.name)
		diagnostic, _ := describeFlagDiagnostic(text, w.flags, path)
		path = strings.TrimPrefix(spellUsageForTree("gregale "+path), "gregale ")
		_, err := fmt.Fprintf(w.dst, "Invalid command flags\n  %s\n  run 'gregale %s --help' for usage\n",
			diagnostic, cliTreeSpellPath(path))
		return len(p), err
	}
	if strings.HasPrefix(text, "Usage of ") || strings.HasPrefix(text, "  -") {
		return len(p), nil
	}
	_, err := io.WriteString(w.dst, text)
	return len(p), err
}

// globalFlagPlacementHint explains a prefix-only global flag given after the
// command: `gregale deploy --non-interactive` failed with a bare "unknown
// flag" (Hunt 12 H12-27).
func globalFlagPlacementHint(diagnostic, path string) string {
	for _, global := range []struct{ name, example string }{
		{"http-timeout", "--http-timeout 90s"},
		{"debug-http", "--debug-http"},
		{"non-interactive", "--non-interactive"},
		{"wait-for-approval", "--wait-for-approval"},
		{"profile", "--profile NAME"},
		{"http-retries", "--http-retries 3"},
	} {
		if diagnostic == "unknown flag --"+global.name || strings.HasPrefix(diagnostic, "unknown flag --"+global.name+"=") {
			return fmt.Sprintf("--%s is a global flag: put it before the command, as in 'gregale %s %s'", global.name, global.example, path)
		}
	}
	return ""
}

// appSettingFlagHint points a setting flag given to `app scale` at the
// command that takes it: `app scale --websocket-enabled` answered only
// "unknown flag" (rc.318 field report).
func appSettingFlagHint(diagnostic, flagSet string) string {
	name, ok := strings.CutPrefix(diagnostic, "unknown flag --")
	if !ok || flagSet != "app scale" {
		return ""
	}
	name, _, _ = strings.Cut(name, "=")
	// `app update` runs the app command's own flags.
	app, ok := lookupCliCommand("app")
	if !ok || !slices.ContainsFunc(app.Flags, func(f cliFlag) bool { return f.Name == name }) {
		return ""
	}
	return fmt.Sprintf("--%s is an app setting, not a scale setting: run 'gregale app update <app> --%s'", name, name)
}

type jsonFlagErrorWriter struct {
	name  string
	dst   io.Writer
	wrote bool
	flags *flag.FlagSet
}

func (w *jsonFlagErrorWriter) Write(p []byte) (int, error) {
	if w.wrote || strings.TrimSpace(string(p)) == "" {
		return len(p), nil
	}
	w.wrote = true
	_, advice := describeFlagDiagnostic(string(p), w.flags, flagDiagnosticPath(w.name))
	advice.HelpArgv = flagDiagnosticHelpArgv(flagDiagnosticPath(w.name), w.name)
	err := writeJSONProblemWithCLI(w.dst, api.Problem{
		Type:    docsSiteURL + "/errors/invalid-request",
		Title:   "Invalid command flags",
		Status:  400,
		Code:    api.CodeValidation,
		Detail:  normalizeFlagDiagnostic(strings.TrimSpace(string(p))),
		DocsURL: cliDocsURL,
	}, 1, &advice)
	return len(p), err
}

// applyJSONFlag consumes --json (or -j / --json=BOOL) before "--" from
// args and sets jsonOutput. Honors FAAS_JSON first, then the persistent
// non-secret config preference, unless --json=false is explicit on the
// command line. Returns the args with the flag
// stripped so downstream dispatch sees only its own flags. If the flag is
// repeated, the last explicit value wins. Idempotent on a second call — safe
// if a subcommand happens to call it.
//
// Recognised boolean spellings (case-insensitive):
//
//	true / yes / on / 1   → enable JSON
//	false / no / off / 0  → disable JSON
//	empty                 → enable JSON (same as bare --json)
//
// run validates the explicit suffix before calling this helper so typos
// cannot silently change output mode. The permissive fallback remains for
// persisted preferences that may have been written by older CLI versions.
func applyJSONFlag(args []string) []string {
	if configured, ok := configuredJSONPreference(); ok {
		jsonOutput = configured
	}
	filtered := make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			filtered = append(filtered, args[i:]...)
			break
		}
		switch {
		case a == "--json" || a == "-j":
			jsonOutput = true
		case strings.HasPrefix(a, "--json="):
			jsonOutput = jsonBoolTrue(a[len("--json="):])
		default:
			filtered = append(filtered, a)
		}
	}
	return filtered
}

func invalidJSONFlagValue(args []string) string {
	invalid := ""
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "--json=") {
			continue
		}
		value := strings.ToLower(strings.TrimPrefix(arg, "--json="))
		switch value {
		case "", requireSignedTrue, "yes", "on", "1", requireSignedFalse, "no", "off", "0":
		default:
			if invalid == "" {
				invalid = value
			}
		}
	}
	return invalid
}

// jsonBoolTrue maps a --json= suffix to a boolean. Falsy spellings
// (false / no / off / 0) disable JSON; everything else (including
// typos and the empty string) enables it. Case-insensitive.
//
// The literal tokens are referenced via the requireSignedTrue /
// requireSignedFalse consts declared in commands_app_security.go:56-59
// (the same ones parseSecretScanFlag in pack.go uses) so goconst
// (golangci-lint v2.4.0) counts the closed-enum literals once across
// the binary instead of separately per switch.
func jsonBoolTrue(s string) bool {
	switch strings.ToLower(s) {
	case requireSignedFalse, "no", "off", "0":
		return false
	}
	return true
}

// writeJSON emits v as one indented JSON object on osStdout. Use
// for scalar DTOs (api.AppResponse, api.AccountResponse, etc.).
// The DTO's JSON tags in pkg/api/dto.go are the single source of
// truth — no risk of drift between the human pretty-printer and
// the wire shape.
func writeJSON(v any) error {
	enc := json.NewEncoder(osStdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// writeJSONTo is the writer-parametrized companion used by commands
// whose pure helpers already accept an output stream. Keeping the
// encoder policy here prevents those commands from silently falling
// back to human output under --json.
func writeJSONTo(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// writeNDJSON emits one JSON object per line on osStdout. Use for
// slices (`[]api.AppResponse`, `[]api.InstanceResponse`, etc.).
// NDJSON is `jq -c '.'`-friendly and streams — a single array at
// end would require buffering the whole response and force scripts
// to know the slice shape (UX §3.2).
func writeNDJSON[T any](items []T) error {
	enc := json.NewEncoder(osStdout)
	for _, it := range items {
		if err := enc.Encode(it); err != nil {
			return err
		}
	}
	return nil
}

// writeJSONProblem marshals p as one JSON line on stderr. printErr
// calls this when jsonOutput is set so `jq .code` works directly
// against the error stream. The single line shape matches the
// RFC 7807 body the server already emits — we don't re-shape it.
func writeJSONProblem(p api.Problem) error {
	return writeJSONProblemTo(os.Stderr, p)
}

func writeJSONProblemTo(w io.Writer, p api.Problem) error {
	_ = whycopy.Complete(&p, whycopy.Values{})
	b, err := json.Marshal(struct {
		api.Problem
		RequestID string `json:"request_id,omitempty"`
	}{Problem: p, RequestID: safeProblemRequestID(p)})
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// Client error metadata supplements the server's stable Problem code.
func writeJSONProblemWithExit(w io.Writer, p api.Problem, code int) error {
	return writeJSONProblemWithCLI(w, p, code, nil)
}

func writeJSONProblemWithCLI(w io.Writer, p api.Problem, code int, advice *cliFlagDiagnostic) error {
	// fix_commands and retryable even from a server that predates them
	// (ADR-20261123230000); p is a copy.
	_ = whycopy.Complete(&p, whycopy.Values{})
	b, err := json.Marshal(struct {
		api.Problem
		Category  string             `json:"category"`
		ExitCode  int                `json:"exit_code"`
		RequestID string             `json:"request_id,omitempty"`
		CLI       *cliFlagDiagnostic `json:"cli,omitempty"`
	}{Problem: p, Category: exitCategory(code), ExitCode: code, RequestID: safeProblemRequestID(p), CLI: advice})
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// resetJSONOutput is for tests only. Production code never calls it.
func resetJSONOutput() { jsonOutput = false }

// jsonOut converts an encoder error from writeJSON / writeNDJSON into
// a printErr call so every JSON branch has the same exit-code mapping.
// Returns 0 on nil (success); otherwise the printErr exit code.
func jsonOut(err error) int {
	if err == nil {
		return 0
	}
	return printErr("JSON encode failed", err)
}

// rejectDuplicateJSONFields rejects duplicate and case-aliased field names
// at every depth before a configuration is decoded into Go structs.
func rejectDuplicateJSONFields(decoder *json.Decoder, document string) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	keys := make(map[string]bool)
	for decoder.More() {
		if delimiter == '{' {
			token, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok {
				return fmt.Errorf("invalid %s object key", document)
			}
			key = strings.ToLower(strings.ToUpper(key))
			if keys[key] {
				return fmt.Errorf("duplicate %s field %q", document, key)
			}
			keys[key] = true
		}
		if err := rejectDuplicateJSONFields(decoder, document); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	return err
}
