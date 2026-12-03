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
		ast.Inspect(f, func(n ast.Node) bool {
			field, value := tlsField(n)
			switch field {
			case "CurvePreferences":
				if !mentions(value, tlsName, "X25519MLKEM768") {
					out = append(out, fmt.Sprintf("%s: CurvePreferences without tls.X25519MLKEM768 turns off hybrid key agreement", at(n)))
				}
			case "MaxVersion":
				if sel, ok := value.(*ast.SelectorExpr); ok && isPkg(sel.X, tlsName) && belowTLS13[sel.Sel.Name] {
					if _, ok := maxVersionAllowed[rel]; !ok {
						out = append(out, fmt.Sprintf("%s: MaxVersion tls.%s cannot negotiate X25519MLKEM768", at(n), sel.Sel.Name))
					}
				}
			}
			return true
		})
	}
	return out, nil
}

// tlsField returns the field name and value of a CurvePreferences or
// MaxVersion setting, as a composite-literal element or an assignment.
func tlsField(n ast.Node) (string, ast.Expr) {
	switch v := n.(type) {
	case *ast.KeyValueExpr:
		if k, ok := v.Key.(*ast.Ident); ok && (k.Name == "CurvePreferences" || k.Name == "MaxVersion") {
			return k.Name, v.Value
		}
	case *ast.AssignStmt:
		if len(v.Lhs) == 1 && len(v.Rhs) == 1 {
			if sel, ok := v.Lhs[0].(*ast.SelectorExpr); ok && (sel.Sel.Name == "CurvePreferences" || sel.Sel.Name == "MaxVersion") {
				return sel.Sel.Name, v.Rhs[0]
			}
		}
	}
	return "", nil
}

func mentions(e ast.Expr, pkg, name string) bool {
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
	var findings []string
	for _, rel := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		if rel == "" || strings.HasPrefix(rel, "docs/") || strings.HasPrefix(rel, selfDir) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil || bytes.IndexByte(data, 0) >= 0 || !bytes.Contains(data, []byte("tlsmlkem")) {
			continue
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		for line := 1; sc.Scan(); line++ {
			if tlsmlkemOff.MatchString(sc.Text()) {
				findings = append(findings, fmt.Sprintf("%s:%d: GODEBUG tlsmlkem=0 turns off hybrid key agreement", rel, line))
			}
		}
	}
	return findings, nil
}
