// JSON parity inventories emitting command families and their tests.
// Both CLI packages keep the same extraction rules and regression fixtures.
package main_test

import (
	"github.com/onebox-faas/faas/cmd/gregale"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// nonJSONAllowList is the closed set of top-level cmdXxx funcs
// that DELIBERATELY emit no JSON. Mirrored in the comment block
// in json_flag.go so the audit list and the rationale stay
// co-located. Both lists must move together when adding or
// removing a non-JSON command.
//
// Keep entries in alphabetical order for review diff readability.
var nonJSONAllowList = map[string]string{
	"cmdCompletion": "shell scripts and completion values are text; interactive installation rejects JSON",
	"cmdAccount":    "delegate leaves; cmdAccountStatus is the only JSON leaf (covered)",
	"cmdLogin":      "interactive paste-code flow",
	"cmdMenu":       "terminal-only action launcher; rejects JSON and delegates to existing guided commands",
	"cmdMfa":        "enroll is the only JSON leaf (covered); others are write-only",
	"cmdOverageCap": "side-effect (set/clear both write-only)",
	"cmdRestore":    "side-effect only; no body",
}

// cmdTrustedPublishers and other operator-side verbs (cmdBackup,
// cmdHostAge, cmdPKI, cmdSignKeys, cmdManifestDispatch,
// cmdReleaseDispatch) moved to cmd/gregalectl/ in PR-6.5 — their
// nonJSONAllowList entries live in cmd/gregalectl/json_parity_test.go.

// TestJSONOutputHonored is the parity gate. Fails loudly when a
// top-level cmdXxx references jsonOutput (or any of its leaves
// does) but no test exercises that branch. Fails loudly when
// an old test gets removed and the reference lingers.
func TestJSONOutputHonored(t *testing.T) {
	jsonCmds, err := collectJSONEmitters()
	if err != nil {
		t.Fatalf("walk jsonOutput emitters: %v", err)
	}
	if len(jsonCmds) == 0 {
		t.Fatal("no jsonOutput emitters found — extractor is broken")
	}

	// Reduce leaf bodies to their top-level dispatcher name.
	topLevel := map[string]bool{}
	for _, name := range jsonCmds {
		top := topLevelDispatcher(name)
		if top == "" {
			t.Errorf("JSON emitter %q does not map to a CLI command", name)
			continue
		}
		topLevel[top] = true
	}

	if len(topLevel) == 0 {
		t.Fatal("no JSON emitters mapped to CLI commands — dispatcher mapping is broken")
	}

	tested, err := jsonTestedTopLevel()
	if err != nil {
		t.Fatalf("walk JSON tests: %v", err)
	}
	if len(tested) == 0 {
		t.Fatal("no JSON-enabled command tests found — extractor is broken")
	}

	for c := range topLevel {
		if _, isAllowlisted := nonJSONAllowList[c]; isAllowlisted {
			continue
		}
		if !tested[c] {
			t.Errorf("top-level dispatcher %q emits JSON (or has JSON-emitting leaves) but no test sets jsonOutput = true for it; add a test or move to nonJSONAllowList with a rationale comment", c)
		}
	}
}

// topLevelDispatcher maps a leaf cmdXxx to its top-level parent
// by walking cliCommands and matching the longest prefix. For
// example, cmdRegistryList → cmdRegistry, cmdAlertAdd → cmdAlerts.
// Top-level handlers and their leaves share the same canonical name.
func topLevelDispatcher(leaf string) string {
	if leaf == "cmdWaitAlertRollback" {
		return "cmdAlerts"
	}
	if leaf == "cmdAgentConnections" {
		return "cmdMcp" // gregale mcp connections list|revoke
	}
	switch leaf {
	case "cmdBrowserRepairCheckout":
		return topLevelDispatcher("cmdPreviewCheckout") // preview checkout --browser-check
	case "cmdHostedProductionFix":
		return topLevelDispatcher("cmdPromotionSubmitFix") // promotion submit-fix
	case "cmdFirstDeploy":
		return topLevelDispatcher("cmdStart") // start's first deploy
	}
	if strings.HasPrefix(leaf, "cmdReleaseEvent") {
		// gregale deployment recovery|handler-check (cmdDeployment leaves)
		return topLevelDispatcher("cmdDeployment")
	}
	if !strings.HasPrefix(leaf, "cmd") {
		return ""
	}
	name := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(leaf, "cmd"), "-", ""))
	bestName, bestLength := "", 0
	for _, singular := range []bool{false, true} {
		for _, command := range *main.CliCommands {
			prefix := strings.ReplaceAll(command.Name, "-", "")
			if singular {
				prefix = strings.TrimSuffix(prefix, "s")
			}
			if strings.HasPrefix(name, prefix) && len(prefix) > bestLength {
				bestName, bestLength = command.Name, len(prefix)
			}
		}
		// Exact prefixes take precedence: cmdDeployTarball belongs to
		// deploy, while cmdDeploysRetry belongs to deploys.
		if bestName != "" {
			break
		}
	}
	if bestName == "" {
		return ""
	}
	var dispatcher strings.Builder
	dispatcher.WriteString("cmd")
	for _, part := range strings.Split(bestName, "-") {
		dispatcher.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}
	return dispatcher.String()
}

// collectJSONEmitters walks every non-test .go file in the
// current package directory and returns the set of func cmdXxx
// names whose body references the package-level jsonOutput
// identifier. Mirrors the AST-walk pattern in
// extractPrintUsageTopics (commands_completion_test.go).
func collectJSONEmitters() ([]string, error) {
	entries, err := os.ReadDir(".")
	if err != nil {
		return nil, err
	}
	var emitters []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, e.Name(), nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			fn, ok := n.(*ast.FuncDecl)
			if !ok {
				return true
			}
			if !strings.HasPrefix(fn.Name.Name, "cmd") {
				return true
			}
			if fn.Body == nil {
				return true
			}
			hasJSON := false
			ast.Inspect(fn.Body, func(inner ast.Node) bool {
				id, ok := inner.(*ast.Ident)
				if !ok {
					return true
				}
				if id.Name == "jsonOutput" {
					hasJSON = true
					return false
				}
				return true
			})
			if hasJSON {
				emitters = append(emitters, fn.Name.Name)
			}
			return true
		})
	}
	return emitters, nil
}

// jsonTestedTopLevel inventories calls inside the enclosing Test function,
// rather than guessing from the test name or borrowing another test's mode.
func jsonTestedTopLevel() (map[string]bool, error) {
	tested := map[string]bool{}
	entries, err := os.ReadDir(".")
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), entry.Name(), nil, 0)
		if err != nil {
			return nil, err
		}
		for name := range jsonTestedFile(file) {
			tested[name] = true
		}
	}

	return tested, nil
}

func hasJSONTestMode(body *ast.BlockStmt) bool {
	enabled := false
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.AssignStmt:
			for index, lhs := range node.Lhs {
				if isJSONOutputTarget(lhs) && index < len(node.Rhs) {
					value, ok := node.Rhs[index].(*ast.Ident)
					if ok && value.Name == "true" {
						enabled = true
					}
				}
			}
		case *ast.BasicLit:
			if node.Kind == token.STRING {
				value, _ := strconv.Unquote(node.Value)
				if value == "--json" || value == "-j" || value == "--json=true" {
					enabled = true
				}
			}
		case *ast.CallExpr:
			method, ok := node.Fun.(*ast.SelectorExpr)
			if ok && method.Sel.Name == "Setenv" && len(node.Args) == 2 {
				key, keyOK := node.Args[0].(*ast.BasicLit)
				value, valueOK := node.Args[1].(*ast.BasicLit)
				if keyOK && valueOK && key.Value == `"FAAS_JSON"` && value.Value == `"1"` {
					enabled = true
				}
			}
		}
		return true
	})
	return enabled
}

func jsonTestedFile(file *ast.File) map[string]bool {
	tested := map[string]bool{}
	for _, declaration := range file.Decls {
		fn, ok := declaration.(*ast.FuncDecl)
		if !ok || !strings.HasPrefix(fn.Name.Name, "Test") || fn.Body == nil || !hasJSONTestMode(fn.Body) {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := testCallee(call.Fun)
			if name == "" {
				return true
			}
			if top := topLevelDispatcher(name); top != "" {
				tested[top] = true
			}
			if name == "run" {
				// Table-driven run tests keep command vectors in literal
				// slices in this same function, sometimes passed via a variable.
				ast.Inspect(fn.Body, func(candidate ast.Node) bool {
					vector, ok := candidate.(*ast.CompositeLit)
					if !ok {
						return true
					}
					if isStringSlice(vector.Type) {
						markJSONCommandVector(tested, vector.Elts)
					} else if table, ok := vector.Type.(*ast.ArrayType); ok && table.Len == nil && isStringSlice(table.Elt) {
						for _, element := range vector.Elts {
							if row, ok := element.(*ast.CompositeLit); ok {
								markJSONCommandVector(tested, row.Elts)
							}
						}
					}
					return true
				})
			}
			return true
		})
	}
	return tested
}

// isJSONOutputTarget matches the JSON switch in either test unit: internal
// tests assign jsonOutput, main_test assigns (*main.JsonOutput) through the
// export_test.go pointer (ADR-982).
func isJSONOutputTarget(lhs ast.Expr) bool {
	if id, ok := lhs.(*ast.Ident); ok {
		return id.Name == "jsonOutput"
	}
	if paren, ok := lhs.(*ast.ParenExpr); ok {
		lhs = paren.X
	}
	star, ok := lhs.(*ast.StarExpr)
	if !ok {
		return false
	}
	selector, ok := star.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := selector.X.(*ast.Ident)
	return ok && pkg.Name == "main" && selector.Sel.Name == "JsonOutput"
}

// testCallee returns the internal name a test calls. main_test reaches
// cmdXxx and run through export_test.go aliases (main.CmdXxx, main.Run)
// that only capitalise the first letter.
func testCallee(fun ast.Expr) string {
	switch fun := fun.(type) {
	case *ast.Ident:
		return fun.Name
	case *ast.SelectorExpr:
		if pkg, ok := fun.X.(*ast.Ident); ok && pkg.Name == "main" {
			return strings.ToLower(fun.Sel.Name[:1]) + fun.Sel.Name[1:]
		}
	}
	return ""
}

func isStringSlice(expr ast.Expr) bool {
	slice, ok := expr.(*ast.ArrayType)
	if !ok || slice.Len != nil {
		return false
	}
	element, ok := slice.Elt.(*ast.Ident)
	return ok && element.Name == "string"
}

func markJSONCommandVector(tested map[string]bool, args []ast.Expr) {
	var words []string
	for _, arg := range args {
		literal, ok := arg.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			break
		}
		value, _ := strconv.Unquote(literal.Value)
		if len(words) == 0 && (value == "--json" || value == "-j" || value == "--json=true") {
			continue
		}
		words = append(words, value)
	}
	if len(words) == 0 {
		return
	}
	// A tree path names its command through the tree: `sandbox job run`
	// is sandbox-jobs, not sandbox.
	if rewritten, err := main.RewriteCliTree(words); err == nil && len(rewritten) > 0 {
		if _, known := main.LookupCliCommand(rewritten[0]); known {
			tested[topLevelDispatcher(cliDispatcherName(rewritten[0]))] = true
			return
		}
	}
	if _, known := main.LookupCliCommand(words[0]); known {
		tested[topLevelDispatcher("cmd"+words[0])] = true
	}
}

// cliDispatcherName is a command's handler name: sandbox-jobs is
// cmdSandboxJobs.
func cliDispatcherName(command string) string {
	name := "cmd"
	for _, part := range strings.Split(command, "-") {
		if part != "" {
			name += strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return name
}

func TestJSONAuditDispatcherMapping(t *testing.T) {
	for _, command := range *main.CliCommands {
		want := "cmd"
		for _, part := range strings.Split(command.Name, "-") {
			want += strings.ToUpper(part[:1]) + part[1:]
		}
		for _, handler := range []string{want, want + "List", "cmd" + command.Name} {
			if got := topLevelDispatcher(handler); got != want {
				t.Errorf("%s maps to %s, want %s", handler, got, want)
			}
		}
	}
	if got := topLevelDispatcher("unrelatedHelper"); got != "" {
		t.Errorf("non-command maps to %s", got)
	}
}

func TestJSONAuditKeepsModeInsideEnclosingTest(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "fixture_test.go", `package main
func TestHumanBefore(t *testing.T) { cmdBindings(nil) }
func TestArbitraryName(t *testing.T) { jsonOutput = true; cmdApps(nil) }
func TestHumanAfter(t *testing.T) { cmdBindings(nil) }
func TestRunJSON(t *testing.T) { _ = "bindings"; for _, args := range [][]string{{"alerts", "--json"}} { run(args) } }
func helper() { jsonOutput = true; cmdBindings(nil) }
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	tested := jsonTestedFile(file)
	if !tested["cmdApps"] || !tested["cmdAlerts"] || tested["cmdBindings"] || len(tested) != 2 {
		t.Fatalf("JSON-tested command families = %v", tested)
	}
}

// ADR-982 moved most CLI tests to main_test, which switches JSON on through
// (*main.JsonOutput) and calls main.CmdXxx / main.Run. The audit must count
// those the same as the internal forms.
func TestJSONAuditCountsExternalTestPackage(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "fixture_test.go", `package main_test
func TestHumanExternal(t *testing.T) { main.CmdBindings(nil) }
func TestExternalJSON(t *testing.T) { (*main.JsonOutput) = true; main.CmdApps(nil) }
func TestExternalRunJSON(t *testing.T) { for _, args := range [][]string{{"alerts", "--json"}} { main.Run(args) } }
func TestOtherPackage(t *testing.T) { (*main.JsonOutput) = true; other.CmdDomains(nil) }
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	tested := jsonTestedFile(file)
	if !tested["cmdApps"] || !tested["cmdAlerts"] || tested["cmdBindings"] || tested["cmdDomains"] || len(tested) != 2 {
		t.Fatalf("JSON-tested command families = %v", tested)
	}
}
