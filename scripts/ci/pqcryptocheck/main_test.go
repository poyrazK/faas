package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckGo(t *testing.T) {
	cases := []struct {
		name string
		rel  string
		src  string
		want []string // substrings, one per finding
	}{
		{
			name: "classic age API outside agekey",
			rel:  "pkg/x/x.go",
			src: `package x
import "filippo.io/age"
var id *age.X25519Identity
func f() { _, _ = age.GenerateX25519Identity(); _, _ = age.ParseX25519Recipient("r") }`,
			want: []string{"age.X25519Identity", "age.GenerateX25519Identity", "age.ParseX25519Recipient"},
		},
		{
			name: "classic age API in tests too",
			rel:  "pkg/x/x_test.go",
			src: `package x
import "filippo.io/age"
func f() { _, _ = age.ParseX25519Identity("k") }`,
			want: []string{"age.ParseX25519Identity"},
		},
		{
			name: "renamed age import",
			rel:  "pkg/x/x.go",
			src: `package x
import fa "filippo.io/age"
var r *fa.X25519Recipient`,
			want: []string{"age.X25519Recipient"},
		},
		{
			name: "agekey may wrap it",
			rel:  "pkg/agekey/agekey.go",
			src: `package agekey
import "filippo.io/age"
func f() { _, _ = age.GenerateX25519Identity() }`,
		},
		{
			name: "generic age API is fine",
			rel:  "pkg/x/x.go",
			src: `package x
import "filippo.io/age"
func f() { _, _ = age.ParseIdentities(nil); _, _ = age.Encrypt(nil) }`,
		},
		{
			name: "fixture in a string does not count",
			rel:  "pkg/x/x_test.go",
			src:  "package x\nimport \"filippo.io/age\"\nvar _ = age.Encrypt\nconst src = `age.ParseX25519Identity(\"k\")`",
		},
		{
			name: "curve preferences without the hybrid group",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
var a = &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256}}
func f(c *tls.Config) { c.CurvePreferences = []tls.CurveID{tls.CurveP384} }`,
			want: []string{"CurvePreferences", "CurvePreferences"},
		},
		{
			name: "curve preferences with the hybrid group",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
var a = &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519MLKEM768, tls.X25519}}`,
		},
		{
			name: "max version below 1.3",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
var a = &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS12}
func f(c *tls.Config) { c.MaxVersion = tls.VersionTLS11 }`,
			want: []string{"MaxVersion tls.VersionTLS12", "MaxVersion tls.VersionTLS11"},
		},
		{
			name: "max version 1.3 and min 1.2 are fine",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
var a = &tls.Config{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS13}`,
		},
		{
			name: "curve list in a local variable",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
var curves = []tls.CurveID{tls.X25519MLKEM768, tls.X25519}
var a = &tls.Config{CurvePreferences: curves}
func f(c *tls.Config) { c.CurvePreferences = curves }`,
		},
		{
			name: "local variable without the hybrid group",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
func f(c *tls.Config) {
	curves := []tls.CurveID{tls.X25519}
	c.CurvePreferences = curves
}`,
			want: []string{"CurvePreferences"},
		},
		{
			name: "nil keeps the default list",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
var a = &tls.Config{CurvePreferences: nil}`,
		},
		{
			name: "append to an empty list without the hybrid group",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
func f(c *tls.Config) { c.CurvePreferences = append([]tls.CurveID(nil), tls.X25519) }`,
			want: []string{"CurvePreferences"},
		},
		{
			name: "append the hybrid group",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
func f(c *tls.Config) { c.CurvePreferences = append(c.CurvePreferences, tls.X25519MLKEM768) }`,
		},
		{
			name: "opaque value in a file that names the hybrid group",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
func curves() []tls.CurveID { return []tls.CurveID{tls.X25519MLKEM768} }
var a = &tls.Config{CurvePreferences: curves()}`,
		},
		{
			name: "opaque value in a file that never names it",
			rel:  "pkg/x/x.go",
			src: `package x
import ("crypto/tls"; "example.com/curves")
var a = &tls.Config{CurvePreferences: curves.Classic()}`,
			want: []string{"CurvePreferences"},
		},
		{
			name: "a field of another type with the same name",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
type opts struct{ CurvePreferences []string; MaxVersion string }
var o = opts{CurvePreferences: []string{"x25519"}, MaxVersion: "1.2"}
var a = &tls.Config{}`,
		},
		{
			name: "elided tls.Config in a slice literal",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
var classic = []tls.CurveID{tls.X25519}
var a = []tls.Config{{CurvePreferences: classic}}
var b = []*tls.Config{{CurvePreferences: classic}}`,
			want: []string{"x.go:4: CurvePreferences", "x.go:5: CurvePreferences"},
		},
		{
			name: "elided tls.Config in a map and a nested slice",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
var classic = []tls.CurveID{tls.X25519}
var a = map[string]*tls.Config{"a": {CurvePreferences: classic}}
var b = [][]tls.Config{{{CurvePreferences: classic}}}`,
			want: []string{"x.go:4: CurvePreferences", "x.go:5: CurvePreferences"},
		},
		{
			name: "elided literal of another type",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
type opts struct{ CurvePreferences []string }
var classic = []string{"x25519"}
var o = []opts{{CurvePreferences: classic}}
var a = &tls.Config{}`,
		},
		{
			name: "same name in another function",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
func a() *tls.Config {
	curves := []tls.CurveID{tls.X25519MLKEM768}
	return &tls.Config{CurvePreferences: curves}
}
func b() []string {
	curves := []string{"x"}
	return curves
}`,
		},
		{
			name: "local shadows a package variable",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
var curves = []tls.CurveID{tls.X25519MLKEM768}
func a() *tls.Config {
	curves := []tls.CurveID{tls.X25519}
	return &tls.Config{CurvePreferences: curves}
}`,
			want: []string{"x.go:6: CurvePreferences"},
		},
		{
			name: "closure reads the outer function's variable",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
func a() func() *tls.Config {
	curves := []tls.CurveID{tls.X25519}
	return func() *tls.Config { return &tls.Config{CurvePreferences: curves} }
}`,
			want: []string{"CurvePreferences"},
		},
		{
			name: "parameter hides a package variable",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
var curves = []tls.CurveID{tls.X25519}
func a(curves []tls.CurveID) *tls.Config { return &tls.Config{CurvePreferences: curves} }`,
			want: []string{"x.go:4: CurvePreferences"},
		},
		{
			name: "zero-value variable appended without the hybrid group",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
func a() *tls.Config {
	var curves []tls.CurveID
	curves = append(curves, tls.X25519)
	return &tls.Config{CurvePreferences: curves}
}`,
			want: []string{"CurvePreferences"},
		},
		{
			name: "zero-value variable left nil",
			rel:  "pkg/x/x.go",
			src: `package x
import "crypto/tls"
func a() *tls.Config {
	var curves []tls.CurveID
	return &tls.Config{CurvePreferences: curves}
}`,
		},
		{
			name: "tests may pin TLS",
			rel:  "pkg/x/x_test.go",
			src: `package x
import "crypto/tls"
var a = &tls.Config{MaxVersion: tls.VersionTLS12, CurvePreferences: []tls.CurveID{tls.X25519}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := checkGo(tc.rel, []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("findings = %q, want %d", got, len(tc.want))
			}
			for i, w := range tc.want {
				if !strings.Contains(got[i], w) {
					t.Errorf("finding %d = %q, want it to mention %q", i, got[i], w)
				}
			}
		})
	}
}

func TestTLSMLKEMOff(t *testing.T) {
	for s, want := range map[string]bool{
		"Environment=GODEBUG=tlsmlkem=0":   true,
		"GODEBUG: tlsmlkem = 0,http2=1":    true,
		"Environment=GODEBUG=tlsmlkem=1":   false,
		"Environment=GODEBUG=x509sha1=0":   false,
		"# never set tlsmlkem off (ADR …)": false,
	} {
		if got := tlsmlkemOff.MatchString(s); got != want {
			t.Errorf("%q: %v, want %v", s, got, want)
		}
	}
}

func TestScanFiles(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("deploy/unit.service", "[Service]\nEnvironment=GODEBUG=tlsmlkem=0\n")
	write("docs/adr/x.md", "GODEBUG=tlsmlkem=0\n")
	write("ok.txt", "tlsmlkem=1\n")
	if err := os.Symlink("ok.txt", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	got, err := scanFiles(root, []string{"deploy/unit.service", "docs/adr/x.md", "ok.txt", "link", "deleted.txt", ""})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.HasPrefix(got[0], "deploy/unit.service:2:") {
		t.Fatalf("findings = %q, want one in deploy/unit.service:2", got)
	}

	if os.Geteuid() == 0 {
		t.Skip("root reads a mode-000 file")
	}
	write("secret.conf", "GODEBUG=tlsmlkem=0\n")
	if err := os.Chmod(filepath.Join(root, "secret.conf"), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := scanFiles(root, []string{"secret.conf"}); err == nil {
		t.Fatal("an unreadable tracked file passed the check")
	}
}
