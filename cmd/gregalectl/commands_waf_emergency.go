package main

// gregalectl waf-emergency (ADR-20261202210153): platform WAF rules for a new
// exploit, checked in-path for every app. Each write reads the
// edge_waf_emergency_rules runtime config value, edits it, compiles the
// result with the gateways' engine and writes it with the version it read,
// so a rule that would not compile never reaches a gateway.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgewaf"
)

const dispatchWAFEmergency = "waf-emergency"

func cmdWAFEmergencyDispatch(args []string) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(osStderr, "gregalectl waf-emergency: missing subcommand; want list|library|stats|check|add|mode|remove")
		return 2
	}
	handlers := map[string]func([]string) int{
		"list": cmdWAFEmergencyList, "library": cmdWAFEmergencyLibrary, "stats": cmdWAFEmergencyStats, "check": cmdWAFEmergencyCheck, "add": cmdWAFEmergencyAdd,
		"mode": cmdWAFEmergencyMode, "remove": cmdWAFEmergencyRemove,
	}
	handler, ok := handlers[args[0]]
	if !ok {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency: unknown subcommand %q\n", args[0])
		return 2
	}
	return handler(args[1:])
}

// wafEmergencyCurrent reads the key's entry and its current rule set: the
// desired value, which an apply may not have reached yet, else the default.
func wafEmergencyCurrent(action string) (operatorSession, api.OperatorRuntimeConfig, api.EdgeWAFEmergencyRuleSet, int) {
	sess, catalog, code := loadOperatorConfigCatalog(action)
	if code != 0 {
		return operatorSession{}, api.OperatorRuntimeConfig{}, api.EdgeWAFEmergencyRuleSet{}, code
	}
	entry, found := findOperatorConfig(catalog.Items, api.EdgeWAFEmergencyRulesKey)
	if !found {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency %s: apid has no %s setting; upgrade apid first\n", action, api.EdgeWAFEmergencyRulesKey)
		return operatorSession{}, api.OperatorRuntimeConfig{}, api.EdgeWAFEmergencyRuleSet{}, 1
	}
	raw := entry.DesiredValue
	if len(raw) == 0 || string(raw) == "null" {
		raw = entry.EffectiveValue
	}
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(`{"rules":[]}`)
	}
	set, err := api.ParseEdgeWAFEmergencyRuleSet(raw)
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency %s: stored value: %v\n", action, err)
		return operatorSession{}, api.OperatorRuntimeConfig{}, api.EdgeWAFEmergencyRuleSet{}, 1
	}
	return sess, entry, set, 0
}

func cmdWAFEmergencyList(args []string) int {
	fs := flagsFlagSet("waf-emergency list")
	if err := fs.Parse(args); err != nil || !wafEmergencyNoPositional(fs, "list") {
		return 2
	}
	_, entry, set, code := wafEmergencyCurrent("list")
	if code != 0 {
		return code
	}
	if jsonEnabled() {
		return emitOperatorJSON(struct {
			api.EdgeWAFEmergencyRuleSet
			Version   int64  `json:"version"`
			Status    string `json:"status"`
			LastError string `json:"last_error,omitempty"`
		}{set, entry.Version, entry.Status, entry.LastError})
	}
	_, _ = fmt.Fprintf(osStdout, "version=%d status=%s rules=%d\n", entry.Version, entry.Status, len(set.Rules))
	if entry.LastError != "" {
		_, _ = fmt.Fprintf(osStdout, "last_error=%s\n", entry.LastError)
	}
	if len(set.Rules) == 0 {
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tMODE\tREFERENCE\tTITLE")
	for _, r := range set.Rules {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.ID, r.Mode, r.Reference, r.Title)
	}
	_ = tw.Flush()
	return 0
}

// cmdWAFEmergencyCheck compiles a rule file without writing anything.
func cmdWAFEmergencyCheck(args []string) int {
	fs := flagsFlagSet("waf-emergency check")
	id := fs.String("id", "", "rule id, GM-0001 to GM-9999")
	ruleFile := fs.String("rule-file", "", "file holding one SecRule (- for stdin)")
	if err := fs.Parse(args); err != nil || !wafEmergencyNoPositional(fs, "check") {
		return 2
	}
	rule, err := readWAFEmergencyRule(*ruleFile)
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency check: %v\n", err)
		return 2
	}
	r := api.EdgeWAFEmergencyRule{ID: strings.TrimSpace(*id), Title: "check", Reference: "check", Mode: api.EdgeWAFEmergencyModeObserve, Rule: rule}
	if _, err := edgewaf.CompileEmergency(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{r}}); err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency check: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(osStdout, "%s compiles (SecLang id %d)\n", r.ID, r.SecLangID())
	return 0
}

func cmdWAFEmergencyAdd(args []string) int {
	fs := flagsFlagSet("waf-emergency add")
	id := fs.String("id", "", "rule id, GM-0001 to GM-9999")
	title := fs.String("title", "", "what the rule stops (shown to customers)")
	reference := fs.String("reference", "", "CVE or advisory (shown to customers)")
	mode := fs.String("mode", api.EdgeWAFEmergencyModeObserve, "observe, block or off")
	ruleFile := fs.String("rule-file", "", "file holding one SecRule (- for stdin)")
	fromLibrary := fs.String("from-library", "", "add the library rule with this id (see waf-emergency library) instead of --title, --reference and --rule-file")
	replace := fs.Bool("replace", false, "replace the rule with this id instead of refusing it")
	mutation := wafEmergencyMutationOptions(fs)
	if err := fs.Parse(args); err != nil || !wafEmergencyNoPositional(fs, "add") {
		return 2
	}
	next, err := wafEmergencyAddRule(*fromLibrary, *id, *title, *reference, *ruleFile)
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency add: %v\n", err)
		if errors.Is(err, errWAFEmergencyLibraryBroken) {
			return 1
		}
		return 2
	}
	next.Mode = *mode
	modeSet := false
	fs.Visit(func(f *flag.Flag) { modeSet = modeSet || f.Name == "mode" })
	return runWAFEmergencyMutation("add", mutation, func(set *api.EdgeWAFEmergencyRuleSet) error {
		i := slices.IndexFunc(set.Rules, func(r api.EdgeWAFEmergencyRule) bool { return r.ID == next.ID })
		switch {
		case i >= 0 && !*replace:
			return fmt.Errorf("%s already exists; pass --replace to change it", next.ID)
		case i >= 0:
			// Replacing narrows or updates a rule; it must not quietly
			// take a rule in block back to observe.
			if !modeSet {
				next.Mode = set.Rules[i].Mode
			}
			if set.Rules[i].Rule != next.Rule {
				_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency add: replacing %s's rule (mode %s)\n  was: %s\n  now: %s\n",
					next.ID, next.Mode, set.Rules[i].Rule, next.Rule)
			}
			set.Rules[i] = next
		default:
			set.Rules = append(set.Rules, next)
		}
		return nil
	})
}

func cmdWAFEmergencyMode(args []string) int {
	fs := flagsFlagSet("waf-emergency mode")
	id := fs.String("id", "", "rule id")
	mode := fs.String("mode", "", "observe, block or off (off is the kill switch)")
	mutation := wafEmergencyMutationOptions(fs)
	if err := fs.Parse(args); err != nil || !wafEmergencyNoPositional(fs, "mode") {
		return 2
	}
	return runWAFEmergencyMutation("mode", mutation, func(set *api.EdgeWAFEmergencyRuleSet) error {
		i := slices.IndexFunc(set.Rules, func(r api.EdgeWAFEmergencyRule) bool { return r.ID == strings.TrimSpace(*id) })
		if i < 0 {
			return fmt.Errorf("no rule %q", *id)
		}
		set.Rules[i].Mode = *mode
		return nil
	})
}

func cmdWAFEmergencyRemove(args []string) int {
	fs := flagsFlagSet("waf-emergency remove")
	id := fs.String("id", "", "rule id")
	mutation := wafEmergencyMutationOptions(fs)
	if err := fs.Parse(args); err != nil || !wafEmergencyNoPositional(fs, "remove") {
		return 2
	}
	return runWAFEmergencyMutation("remove", mutation, func(set *api.EdgeWAFEmergencyRuleSet) error {
		n := len(set.Rules)
		set.Rules = slices.DeleteFunc(set.Rules, func(r api.EdgeWAFEmergencyRule) bool { return r.ID == strings.TrimSpace(*id) })
		if len(set.Rules) == n {
			return fmt.Errorf("no rule %q", *id)
		}
		return nil
	})
}

type wafEmergencyMutation struct {
	reason, traceID *string
	yes             *bool
}

func wafEmergencyMutationOptions(fs *flag.FlagSet) wafEmergencyMutation {
	return wafEmergencyMutation{
		reason:  fs.String("reason", "", "audit reason (3..500 characters)"),
		traceID: fs.String("trace-id", "", "OTel 32-char-hex trace id (auto-generated when empty)"),
		yes:     fs.Bool("yes", false, "acknowledge the change to every app's traffic"),
	}
}

// runWAFEmergencyMutation edits the current set, compiles the result and
// writes it with the version it read.
func runWAFEmergencyMutation(action string, mutation wafEmergencyMutation, edit func(*api.EdgeWAFEmergencyRuleSet) error) int {
	reason, ok := validateConfigMutation("waf-emergency "+action, *mutation.reason, *mutation.yes)
	if !ok {
		return 2
	}
	traceID, ok := configMutationTraceID("waf-emergency "+action, *mutation.traceID)
	if !ok {
		return 2
	}
	sess, entry, set, code := wafEmergencyCurrent(action)
	if code != 0 {
		return code
	}
	if !configHotMutationAllowed("waf-emergency "+action, entry) {
		return 2
	}
	if err := edit(&set); err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency %s: %v\n", action, err)
		return 2
	}
	if set.Rules == nil {
		set.Rules = []api.EdgeWAFEmergencyRule{}
	}
	// The gateways compile with the same engine; refusing here keeps a
	// value every gateway would refuse out of the store.
	engine, err := edgewaf.CompileEmergency(set)
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency %s: %v\n", action, err)
		return 2
	}
	value, err := json.Marshal(set)
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency %s: %v\n", action, err)
		return 1
	}
	expected := entry.Version
	request := operatorConfigPatchRequest{Value: value, Reason: reason, ExpectedVersion: &expected}
	headers := make(http.Header)
	headers.Set(operatorTraceIDHeader, traceID)
	var response api.OperatorRuntimeConfig
	if err := newOperatorHTTPClient(&sess).doJSONWithHeaders(context.Background(), http.MethodPatch,
		"/v1/admin/config/"+url.PathEscape(api.EdgeWAFEmergencyRulesKey), request, &response, true, nil, headers); err != nil {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency %s: %v\n", action, err)
		return 1
	}
	if jsonEnabled() {
		return emitOperatorJSON(operatorConfigMutationOutput{OperatorRuntimeConfig: response, TraceID: traceID})
	}
	_, _ = fmt.Fprintf(osStdout, "config_key=%s version=%d status=%s rules=%d active=%d\ntrace_id=%s\n",
		response.Key, response.Version, response.Status, len(set.Rules), engine.Active(), traceID)
	_, _ = fmt.Fprintln(osStdout, "gateways apply it within seconds; gregalectl config show --key "+api.EdgeWAFEmergencyRulesKey+" shows the apply status")
	return 0
}

func readWAFEmergencyRule(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("--rule-file is required")
	}
	var b []byte
	var err error
	if path == "-" {
		b, err = io.ReadAll(io.LimitReader(os.Stdin, api.EdgeWAFEmergencyRuleBytes+1))
	} else {
		var f *os.File
		if f, err = os.Open(path); err == nil { //nolint:forbidigo // path is an explicit, operator-supplied rule file.
			defer func() { _ = f.Close() }()
			b, err = io.ReadAll(io.LimitReader(f, api.EdgeWAFEmergencyRuleBytes+1))
		}
	}
	if err != nil {
		return "", fmt.Errorf("read rule: %w", err)
	}
	if len(b) > api.EdgeWAFEmergencyRuleBytes {
		return "", fmt.Errorf("rule is over %d bytes", api.EdgeWAFEmergencyRuleBytes)
	}
	return strings.TrimSpace(string(b)), nil
}

func wafEmergencyNoPositional(fs *flag.FlagSet, action string) bool {
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintf(osStderr, "gregalectl waf-emergency %s: positional arguments are not accepted\n", action)
		return false
	}
	return true
}
