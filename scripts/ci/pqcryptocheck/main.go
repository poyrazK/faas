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
		c := newCurveCheck(f, tlsName)
		ast.Inspect(f, func(n ast.Node) bool {
			for _, s := range tlsSettings(n, tlsName, c.configs) {
				switch s.field {
				case "CurvePreferences":
					if !c.ok(s.value, 0, true) {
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
// the elements of a tls.Config literal (configs holds those whose type is
// elided), those of another literal whose value names crypto/tls (a struct
// of another type that happens to have the field name does not count), or
// an assignment to the field.
func tlsSettings(n ast.Node, tlsName string, configs map[*ast.CompositeLit]bool) []tlsSetting {
	switch v := n.(type) {
	case *ast.CompositeLit:
		config := isSel(v.Type, tlsName, "Config") || configs[v]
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

// elidedConfigs returns the tls.Config literals whose type is elided
// inside a slice, array or map literal: []tls.Config{{...}},
// map[string]*tls.Config{"a": {...}}, nested ones included.
func elidedConfigs(f *ast.File, tlsName string) map[*ast.CompositeLit]bool {
	out := map[*ast.CompositeLit]bool{}
	var mark func(lit *ast.CompositeLit, typ ast.Expr)
	mark = func(lit *ast.CompositeLit, typ ast.Expr) {
		var elt ast.Expr
		switch t := unwrapType(typ).(type) {
		case *ast.ArrayType:
			elt = t.Elt
		case *ast.MapType:
			elt = t.Value
		default:
			return
		}
		for _, el := range lit.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				el = kv.Value
			}
			child, ok := el.(*ast.CompositeLit)
			if !ok || child.Type != nil {
				continue
			}
			if isSel(unwrapType(elt), tlsName, "Config") {
				out[child] = true
			} else {
				mark(child, elt)
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.CompositeLit); ok && lit.Type != nil {
			mark(lit, lit.Type)
		}
		return true
	})
	return out
}

// unwrapType strips pointers and parentheses from a type expression.
func unwrapType(e ast.Expr) ast.Expr {
	for {
		switch v := e.(type) {
		case *ast.StarExpr:
			e = v.X
		case *ast.ParenExpr:
			e = v.X
		default:
			return e
		}
	}
}

// curveCheck decides whether a CurvePreferences value keeps
// X25519MLKEM768.
type curveCheck struct {
	tls string
	// defs are the values each function (nil for the file) gives a name:
	// a lint heuristic, scoped by function rather than by block.
	defs map[defKey][]ast.Expr
	// parents maps each node to the node that contains it.
	parents map[ast.Node]ast.Node
	// configs are the elided-type tls.Config literals.
	configs map[*ast.CompositeLit]bool
	// fileHasHybrid is whether the file names tls.X25519MLKEM768 at all.
	fileHasHybrid bool
}

type defKey struct {
	fn   ast.Node
	name string
}

// zeroValue stands for a variable declared without a value: nil, for a
// CurvePreferences slice.
var zeroValue = ast.NewIdent("nil")

func newCurveCheck(f *ast.File, tlsName string) curveCheck {
	c := curveCheck{
		tls:           tlsName,
		defs:          map[defKey][]ast.Expr{},
		parents:       map[ast.Node]ast.Node{},
		configs:       elidedConfigs(f, tlsName),
		fileHasHybrid: mentions(f, tlsName, "X25519MLKEM768"),
	}
	var stack []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if len(stack) > 0 {
			c.parents[n] = stack[len(stack)-1]
		}
		stack = append(stack, n)
		return true
	})
	add := func(at ast.Node, name *ast.Ident, value ast.Expr) {
		if name.Name == "_" {
			return
		}
		k := defKey{fn: c.enclosingFuncs(at)[0], name: name.Name}
		c.defs[k] = append(c.defs[k], value)
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.ValueSpec:
			for i, id := range v.Names {
				switch {
				case len(v.Values) == 0:
					add(v, id, zeroValue)
				case len(v.Values) == len(v.Names):
					add(v, id, v.Values[i])
				default:
					add(v, id, nil)
				}
			}
		case *ast.AssignStmt:
			for i, l := range v.Lhs {
				id, ok := l.(*ast.Ident)
				if !ok {
					continue
				}
				if len(v.Lhs) == len(v.Rhs) {
					add(v, id, v.Rhs[i])
				} else {
					add(v, id, nil)
				}
			}
		case *ast.RangeStmt:
			for _, e := range []ast.Expr{v.Key, v.Value} {
				if id, ok := e.(*ast.Ident); ok {
					add(v, id, nil)
				}
			}
		case *ast.FuncType:
			// A function's parameters and named results hide outer names
			// with values the checker cannot see. A func type elsewhere (a
			// field, an interface method) declares nothing.
			switch c.parents[v].(type) {
			case *ast.FuncDecl, *ast.FuncLit:
			default:
				return true
			}
			for _, fl := range []*ast.FieldList{v.Params, v.Results} {
				if fl == nil {
					continue
				}
				for _, field := range fl.List {
					for _, id := range field.Names {
						add(id, id, nil)
					}
				}
			}
		}
		return true
	})
	return c
}

// enclosingFuncs returns the functions around n, innermost first, ending
// with nil for the file scope. A function's own parameters count as inside
// it.
func (c curveCheck) enclosingFuncs(n ast.Node) []ast.Node {
	var out []ast.Node
	for p := c.parents[n]; p != nil; p = c.parents[p] {
		switch p.(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			out = append(out, p)
		}
	}
	return append(out, nil)
}

// lookup returns the values the innermost function around id (or the
// file) gives its name, and whether there are any.
func (c curveCheck) lookup(id *ast.Ident) ([]ast.Expr, bool) {
	for _, fn := range c.enclosingFuncs(id) {
		if defs, ok := c.defs[defKey{fn: fn, name: id.Name}]; ok {
			return defs, true
		}
	}
	return nil, false
}

// ok reports whether e keeps X25519MLKEM768. nil keeps Go's default list,
// which leads with it, when nilOK: a CurvePreferences value, but not an
// append argument, where nil adds nothing. A variable set in the same
// function or file is followed to its values, all of which must keep it;
// append keeps it when any argument does. A value the checker cannot see
// into (a call, a parameter, another package's variable, a struct field)
// passes only if the file names tls.X25519MLKEM768 somewhere.
func (c curveCheck) ok(e ast.Expr, depth int, nilOK bool) bool {
	if depth > 4 {
		return c.fileHasHybrid
	}
	switch v := e.(type) {
	case *ast.ParenExpr:
		return c.ok(v.X, depth+1, nilOK)
	case *ast.CompositeLit:
		return mentions(v, c.tls, "X25519MLKEM768")
	case *ast.SelectorExpr:
		if isPkg(v.X, c.tls) {
			return v.Sel.Name == "X25519MLKEM768"
		}
	case *ast.Ident:
		if v == zeroValue {
			return nilOK
		}
		defs, found := c.lookup(v)
		if !found {
			if v.Name == "nil" {
				return nilOK
			}
			break
		}
		for _, d := range defs {
			if !c.ok(d, depth+1, nilOK) {
				return false
			}
		}
		return true
	case *ast.CallExpr:
		if fn, ok := v.Fun.(*ast.Ident); ok && fn.Name == "append" {
			for _, a := range v.Args {
				if c.ok(a, depth+1, false) {
					return true
				}
			}
			return false
		}
	}
	return c.fileHasHybrid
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
