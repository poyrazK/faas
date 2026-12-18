package api

// Playwright MCP through Gregale MCP (ADR-20261202083459 §4). A browser
// action of kind mcp calls one Playwright MCP tool in the session's guest,
// where gregale-browser keeps one playwright-mcp attached to the session's
// browser, so snapshot refs stay valid between calls. Only the tools below
// are called, each with only the arguments listed: the code-running tools
// (browser_evaluate, browser_run_code_unsafe, browser_install) and the
// arguments that write files (filename) are never passed.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// SandboxBrowserActionMCP is the action kind that calls a Playwright MCP
// tool.
const SandboxBrowserActionMCP = "mcp"

// SandboxBrowserMCPScreenshotTool is answered by gregale-browser itself: it
// stores the viewport as the action's screenshot (ADR-20261117065818 §5)
// rather than returning an image in the action's output.
const SandboxBrowserMCPScreenshotTool = "browser_take_screenshot"

// SandboxBrowserMCPDragTool drags one element onto another
// (ADR-20261211201414 §6); apid admits it only with the form actions switch
// on.
const SandboxBrowserMCPDragTool = "browser_drag"

// SandboxBrowserMCPTools maps each Playwright MCP tool an mcp action may
// call to the arguments it may pass (@playwright/mcp 0.0.83's schemas).
var SandboxBrowserMCPTools = map[string][]string{
	"browser_navigate":              {"url"},
	"browser_snapshot":              {"target", "depth", "boxes"},
	"browser_click":                 {"element", "target", "doubleClick", "button", "modifiers"},
	"browser_type":                  {"element", "target", "text", "submit", "slowly"},
	"browser_press_key":             {"key"},
	"browser_select_option":         {"element", "target", "values"},
	"browser_hover":                 {"element", "target"},
	"browser_wait_for":              {"time", "text", "textGone"},
	SandboxBrowserMCPScreenshotTool: {"fullPage"},
	"browser_tabs":                  {"action", "index", "url"},
	"browser_file_upload":           {"paths"},
	SandboxBrowserMCPDragTool:       {"startElement", "startTarget", "endElement", "endTarget"},
}

// SandboxBrowserMCPToolNames is SandboxBrowserMCPTools' names, sorted.
func SandboxBrowserMCPToolNames() []string {
	names := make([]string, 0, len(SandboxBrowserMCPTools))
	for name := range SandboxBrowserMCPTools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// CanonicalSandboxBrowserMCPArguments is a tool call's arguments as one
// canonical JSON object text (keys sorted, no spaces), so an action's
// stored arguments compare equal to a retry's. Absent or null arguments
// are {}.
func CanonicalSandboxBrowserMCPArguments(raw json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return "{}", nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil || dec.More() {
		return "", fmt.Errorf("arguments must be a JSON object")
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return "", fmt.Errorf("arguments must be a JSON object")
	}
	return string(out), nil
}

// ValidateSandboxBrowserMCPCall checks an mcp action's tool and its
// canonical arguments for a session whose network mode is network. It
// returns why the call is refused, or "". apid and vmmd both apply it.
func ValidateSandboxBrowserMCPCall(tool, arguments, network string) string {
	allowed, ok := SandboxBrowserMCPTools[tool]
	if !ok {
		return "tool must be one of " + strings.Join(SandboxBrowserMCPToolNames(), ", ")
	}
	if arguments == "" {
		arguments = "{}"
	}
	if len(arguments) > SandboxBrowserMCPArgumentsMaxBytes {
		return fmt.Sprintf("arguments are larger than %d bytes", SandboxBrowserMCPArgumentsMaxBytes)
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &args); err != nil || args == nil {
		return "arguments must be a JSON object"
	}
	for name := range args {
		if !slices.Contains(allowed, name) {
			if len(allowed) == 0 {
				return tool + " takes no arguments"
			}
			return fmt.Sprintf("%s takes only %s; got %q", tool, strings.Join(allowed, ", "), name)
		}
	}
	str := func(name string) (string, bool, string) {
		raw, ok := args[name]
		if !ok {
			return "", false, ""
		}
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", true, name + " must be a string"
		}
		return s, true, ""
	}
	strs := func(name string) ([]string, bool, string) {
		raw, ok := args[name]
		if !ok {
			return nil, false, ""
		}
		var v []string
		if json.Unmarshal(raw, &v) != nil {
			return nil, true, name + " must be an array of strings"
		}
		return v, true, ""
	}
	badURL := func() string {
		if network == SandboxNetworkWeb {
			return "url must be an http or https URL of a public host on port 80 or 443"
		}
		return "url must be an http URL on the session's own localhost (the session has no web access)"
	}
	switch tool {
	case "browser_navigate":
		u, ok, problem := str("url")
		if problem != "" {
			return problem
		}
		if !ok || !ValidSandboxActionURL(u, network) {
			return badURL()
		}
	case "browser_tabs":
		if u, ok, problem := str("url"); problem != "" {
			return problem
		} else if ok && !ValidSandboxActionURL(u, network) {
			return badURL()
		}
	case "browser_type":
		t, ok, problem := str("text")
		if problem != "" {
			return problem
		}
		if !ok || utf8.RuneCountInString(t) > SandboxBrowserTypeMaxChars || !utf8.ValidString(t) || strings.ContainsRune(t, 0) {
			return fmt.Sprintf("browser_type needs text of at most %d characters", SandboxBrowserTypeMaxChars)
		}
	case "browser_select_option":
		v, ok, problem := strs("values")
		if problem != "" {
			return problem
		}
		if !ok || len(v) == 0 || len(v) > SandboxBrowserSelectValuesMax {
			return fmt.Sprintf("browser_select_option takes 1-%d values", SandboxBrowserSelectValuesMax)
		}
	case SandboxBrowserMCPScreenshotTool:
		// ADR-20261208072512 §1: the whole page, within the screenshot cap.
		if raw, ok := args["fullPage"]; ok {
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				return "fullPage must be true or false"
			}
		}
	case SandboxBrowserMCPDragTool:
		for _, name := range []string{"startTarget", "endTarget"} {
			v, ok, problem := str(name)
			if problem != "" {
				return problem
			}
			if !ok || v == "" || utf8.RuneCountInString(v) > SandboxBrowserSelectorMaxChars {
				return fmt.Sprintf("browser_drag needs %s, 1 to %d characters", name, SandboxBrowserSelectorMaxChars)
			}
		}
	case "browser_file_upload":
		paths, _, problem := strs("paths")
		if problem != "" {
			return problem
		}
		if len(paths) > SandboxBrowserUploadPathsMax {
			return fmt.Sprintf("browser_file_upload takes at most %d paths", SandboxBrowserUploadPathsMax)
		}
		for _, p := range paths {
			if !ValidSandboxUploadPath(p) {
				return "each upload path must be a clean path of a file under /workspace"
			}
		}
	}
	return ""
}
