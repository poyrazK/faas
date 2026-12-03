// Command pqcryptocheck keeps key establishment post-quantum ready
// (ADR-20261203090749 §1 and §7). It fails on:
//
//   - age's X25519-only API (age.X25519Identity, age.X25519Recipient,
//     age.GenerateX25519Identity, age.ParseX25519Identity,
//     age.ParseX25519Recipient) anywhere outside pkg/agekey: code names
//     *agekey.Identity and *agekey.Recipient so a seal domain can move to a
//     hybrid key by rotation alone;
//   - a crypto/tls Config (non-test code) whose CurvePreferences leave out
//     tls.X25519MLKEM768, or whose MaxVersion is below TLS 1.3, which
//     hybrid key agreement needs;
//   - GODEBUG tlsmlkem=0 in any tracked file outside docs/.
//
// There is no baseline: the tree is clean and must stay clean.
package main

import (
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// classicOnly is age's API that can only hold an X25519 key.
var classicOnly = map[string]bool{
	"X25519Identity":         true,
	"X25519Recipient":        true,
	"GenerateX25519Identity": true,
	"ParseX25519Identity":    true,
	"ParseX25519Recipient":   true,
}

// agekeyDir is the one package that wraps age's X25519 API.
const agekeyDir = "pkg/agekey/"

// selfDir holds this checker, whose sources and fixtures name what it bans.
const selfDir = "scripts/ci/pqcryptocheck/"

// belowTLS13 are the crypto/tls versions that cannot negotiate X25519MLKEM768.
var belowTLS13 = map[string]bool{"VersionTLS12": true, "VersionTLS11": true, "VersionTLS10": true, "VersionSSL30": true}

// maxVersionAllowed names files that may cap TLS below 1.3 for a named peer,
// with the reason. Empty today.
var maxVersionAllowed = map[string]string{}

var tlsmlkemOff = regexp.MustCompile(`tlsmlkem\s*=\s*0`)

func main() {
	root := flag.String("root", ".", "repository root")
	flag.Parse()
	findings, err := scan(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pqcryptocheck:", err)
		os.Exit(2)
	}
	if len(findings) == 0 {
		return
	}
	for _, f := range findings {
		fmt.Println(f)
	}
	fmt.Fprintf(os.Stderr, "pqcryptocheck: %d finding(s); see ADR-20261203090749\n", len(findings))
	os.Exit(1)
}

func scan(root string) ([]string, error) {
	var findings []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			return skipDir(root, p, rel, d.Name())
		}
		if !strings.HasSuffix(rel, ".go") || strings.HasPrefix(rel, selfDir) {
			return nil
		}
		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		found, err := checkGo(rel, src)
		if err != nil {
			return err
		}
		findings = append(findings, found...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	godebug, err := scanTracked(root)
	if err != nil {
		return nil, err
	}
	findings = append(findings, godebug...)
	sort.Strings(findings)
	return findings, nil
}

// skipDir leaves out VCS and dependency trees and nested modules, which
// do not build into the platform binaries.
func skipDir(root, p, rel, name string) error {
	if rel == "." {
		return nil
	}
	if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "testdata" {
		return filepath.SkipDir
	}
	if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
		return filepath.SkipDir
	}
	return nil
}

// checkGo reports the findings in one Go file.
func checkGo(rel string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var out []string
	ageName, tlsName := importName(f, "filippo.io/age", "age"), importName(f, "crypto/tls", "tls")
	at := func(n ast.Node) string { return fmt.Sprintf("%s:%d", rel, fset.Position(n.Pos()).Line) }
	if ageName != "" && !strings.HasPrefix(rel, agekeyDir) {
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && isPkg(sel.X, ageName) && classicOnly[sel.Sel.Name] {
				out = append(out, fmt.Sprintf("%s: age.%s holds only a classic key; use pkg/agekey", at(sel), sel.Sel.Name))
			}
			return true
		})
	}
	if tlsName != "" && !strings.HasSuffix(rel, "_test.go") {
		c := curveCheck{tls: tlsName, defs: localDefs(f), fileHasHybrid: mentions(f, tlsName, "X25519MLKEM768")}
		ast.Inspect(f, func(n ast.Node) bool {
			for _, s := range tlsSettings(n, tlsName) {
				switch s.field {
				case "CurvePreferences":
					if !c.ok(s.value, 0) {
						out = append(out, fmt.Sprintf("%s: CurvePreferences without tls.X25519MLKEM768 turns off hybrid key agreement", at(s.at)))
					}
				case "MaxVersion":
					if sel, ok := s.value.(*ast.SelectorExpr); ok && isPkg(sel.X, tlsName) && belowTLS13[sel.Sel.Name] {
						if _, ok := maxVersionAllowed[rel]; !ok {
							out = append(out, fmt.Sprintf("%s: MaxVersion tls.%s cannot negotiate X25519MLKEM768", at(s.at), sel.Sel.Name))
						}
					}
				}
			}
			return true
		})
	}
	return out, nil
}

// tlsSetting is one CurvePreferences or MaxVersion setting.
type tlsSetting struct {
	field string
	value ast.Expr
	at    ast.Node
}

// tlsSettings returns the CurvePreferences and MaxVersion settings n makes:
// the elements of a tls.Config literal, those of another literal whose value
// names crypto/tls (a struct of another type that happens to have the field
// name does not count), or an assignment to the field.
func tlsSettings(n ast.Node, tlsName string) []tlsSetting {
	switch v := n.(type) {
	case *ast.CompositeLit:
		config := isSel(v.Type, tlsName, "Config")
		var out []tlsSetting
		for _, el := range v.Elts {
			kv, ok := el.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			if k, ok := kv.Key.(*ast.Ident); ok && tlsFields[k.Name] && (config || mentionsPkg(kv.Value, tlsName)) {
				out = append(out, tlsSetting{field: k.Name, value: kv.Value, at: kv})
			}
		}
		return out
	case *ast.AssignStmt:
		if len(v.Lhs) == 1 && len(v.Rhs) == 1 {
			if sel, ok := v.Lhs[0].(*ast.SelectorExpr); ok && tlsFields[sel.Sel.Name] {
				return []tlsSetting{{field: sel.Sel.Name, value: v.Rhs[0], at: v}}
			}
		}
	}
	return nil
}

var tlsFields = map[string]bool{"CurvePreferences": true, "MaxVersion": true}

// curveCheck decides whether a CurvePreferences value keeps
// X25519MLKEM768.
type curveCheck struct {
	tls string
	// defs are the values the file gives each variable or constant name.
	defs map[string][]ast.Expr
	// fileHasHybrid is whether the file names tls.X25519MLKEM768 at all.
	fileHasHybrid bool
}

// ok reports whether e keeps X25519MLKEM768. nil keeps Go's default list,
// which leads with it. A variable or constant set in the same file is
// followed to its values, all of which must keep it; append keeps it when
// any argument but the nil base does. A value the checker cannot see into
// (a call, another package's variable, a struct field) passes only if the
// file names tls.X25519MLKEM768 somewhere.
func (c curveCheck) ok(e ast.Expr, depth int) bool {
	if depth > 4 {
		return c.fileHasHybrid
	}
	switch v := e.(type) {
	case *ast.ParenExpr:
		return c.ok(v.X, depth+1)
	case *ast.CompositeLit:
		return mentions(v, c.tls, "X25519MLKEM768")
	case *ast.SelectorExpr:
		if isPkg(v.X, c.tls) {
			return v.Sel.Name == "X25519MLKEM768"
		}
	case *ast.Ident:
		if v.Name == "nil" {
			return true
		}
		if defs, ok := c.defs[v.Name]; ok {
			for _, d := range defs {
				if !c.ok(d, depth+1) {
					return false
				}
			}
			return true
		}
	case *ast.CallExpr:
		if fn, ok := v.Fun.(*ast.Ident); ok && fn.Name == "append" {
			for _, a := range v.Args {
				if !isPkg(a, "nil") && c.ok(a, depth+1) {
					return true
				}
			}
			return false
		}
	}
	return c.fileHasHybrid
}

// localDefs maps each name a file declares or assigns with a value to those
// values. Scopes are ignored: a lint heuristic, not a type checker.
func localDefs(f *ast.File) map[string][]ast.Expr {
	defs := map[string][]ast.Expr{}
	add := func(names []ast.Expr, values []ast.Expr) {
		if len(names) != len(values) {
			return
		}
		for i, n := range names {
			if id, ok := n.(*ast.Ident); ok && id.Name != "_" {
				defs[id.Name] = append(defs[id.Name], values[i])
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.ValueSpec:
			names := make([]ast.Expr, len(v.Names))
			for i, id := range v.Names {
				names[i] = id
			}
			add(names, v.Values)
		case *ast.AssignStmt:
			add(v.Lhs, v.Rhs)
		}
		return true
	})
	return defs
}

func isSel(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	return ok && isPkg(sel.X, pkg) && sel.Sel.Name == name
}

// mentionsPkg reports whether e names anything from pkg.
func mentionsPkg(e ast.Expr, pkg string) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && isPkg(sel.X, pkg) {
			found = true
		}
		return !found
	})
	return found
}

func mentions(e ast.Node, pkg, name string) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && isPkg(sel.X, pkg) && sel.Sel.Name == name {
			found = true
		}
		return !found
	})
	return found
}

func isPkg(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

// importName returns the name path is imported under, or "".
func importName(f *ast.File, path, def string) string {
	for _, imp := range f.Imports {
		if strings.Trim(imp.Path.Value, `"`) != path {
			continue
		}
		if imp.Name != nil {
			return imp.Name.Name
		}
		return def
	}
	return ""
}

// scanTracked looks for GODEBUG tlsmlkem=0 in every tracked file but docs.
func scanTracked(root string) ([]string, error) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	return scanFiles(root, strings.Split(strings.TrimRight(string(out), "\x00"), "\x00"))
}

// scanFiles looks for GODEBUG tlsmlkem=0 in rels under root. A file deleted
// in the working tree, a symlink (its in-tree target is listed itself) and
// a submodule are skipped; a file that cannot be read fails the check
// rather than passing unread.
func scanFiles(root string, rels []string) ([]string, error) {
	var findings []string
	for _, rel := range rels {
		if rel == "" || strings.HasPrefix(rel, "docs/") || strings.HasPrefix(rel, selfDir) {
			continue
		}
		path := filepath.Join(root, rel)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", rel, err)
		}
		if bytes.IndexByte(data, 0) >= 0 || !bytes.Contains(data, []byte("tlsmlkem")) {
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		for line := 1; sc.Scan(); line++ {
			if tlsmlkemOff.MatchString(sc.Text()) {
				findings = append(findings, fmt.Sprintf("%s:%d: GODEBUG tlsmlkem=0 turns off hybrid key agreement", rel, line))
			}
		}
		if err := sc.Err(); err != nil {
			return nil, fmt.Errorf("read %s: %w", rel, err)
		}
	}
	return findings, nil
}
