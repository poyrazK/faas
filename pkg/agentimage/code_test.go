// adr: 20261226200000
package agentimage

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcode"
)

func codeOf(t *testing.T, root, file string, entries ...entry) Code {
	t.Helper()
	got, err := Codes(archive(t, entries...), root, []string{file})
	if err != nil {
		t.Fatal(err)
	}
	if !ValidDigest(got[file].Digest) {
		t.Fatalf("code %+v", got[file])
	}
	return got[file]
}

func TestCodeNamesThePackage(t *testing.T) {
	pkg, lock := entry{name: "app/package.json", body: "{}"}, entry{name: "app/package-lock.json", body: "{}"}
	agent := entry{name: "app/agents/support.ts", body: "export default 1"}
	base := codeOf(t, "app", "agents/support.ts", pkg, lock, agent)
	if base.Dir != "app" || base.File != "agents/support.ts" {
		t.Fatalf("code %+v", base)
	}
	same := map[string]Code{
		"files outside, installed packages and generated files": codeOf(t, "app", "agents/support.ts", pkg, lock, agent, entry{name: "README.md", body: "x"},
			entry{name: "app/node_modules/zod/index.js", body: "x"}, entry{name: "app/Dockerfile", body: "FROM x"}),
		"packed on its own": codeOf(t, ".", "agents/support.ts", entry{name: "package.json", body: "{}"}, entry{name: "package-lock.json", body: "{}"},
			entry{name: "agents/support.ts", body: agent.body}),
		"found from the repository's root": codeOf(t, ".", "app/agents/support.ts", pkg, lock, agent, entry{name: "package.json", body: "other"}),
	}
	for name, got := range same {
		if got.Digest != base.Digest || got.File != base.File {
			t.Errorf("%s changed the code: %+v", name, got)
		}
	}
	other := map[string]Code{
		"a package file": codeOf(t, "app", "agents/support.ts", pkg, lock, agent, entry{name: "app/lib/x.ts", body: "x"}),
		"another agent":  codeOf(t, "app", "agents/sales.ts", pkg, lock, agent, entry{name: "app/agents/sales.ts", body: agent.body}),
	}
	for name, got := range other {
		if got.Digest == base.Digest {
			t.Errorf("%s kept the digest", name)
		}
	}
}

func TestCodeErrors(t *testing.T) {
	agent, pkg := entry{name: "agent.ts", body: "x"}, entry{name: "package.json", body: "{}"}
	for want, entries := range map[string][]entry{
		"is not a file":   {pkg},
		"no package.json": {agent},
		"has no lockfile": {agent, pkg},
	} {
		_, err := Codes(archive(t, entries...), ".", []string{"agent.ts"})
		var code *CodeError
		if !errors.As(err, &code) || !strings.Contains(err.Error(), want) {
			t.Errorf("%v; want %q", err, want)
		}
	}
}

func TestWriteContextReplacesTheRecipe(t *testing.T) {
	entries := []entry{{name: "package.json", body: "{}"}, {name: "yarn.lock", body: "l"}, {name: ".yarnrc.yml", body: "y"}, {name: "agent.ts", body: "x"},
		{name: "Dockerfile", body: "FROM evil"}, {name: ".dockerignore", body: "agent.ts"}, {name: "node_modules/a/b.js", body: "x"}}
	code := codeOf(t, ".", "agent.ts", entries...)
	var out bytes.Buffer
	if err := code.WriteContext(archive(t, entries...), &out); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(&out)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, twice := got[h.Name]; twice {
			t.Fatalf("%s is there twice", h.Name)
		}
		raw, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = string(raw)
	}
	if len(got) != 6 || got["agent.ts"] != "x" || got[agentcode.EntryFile] != agentcode.Entry("agent.ts") ||
		!strings.Contains(got[Dockerfile], "yarn install --immutable") || strings.Contains(got[Dockerfile], "evil") {
		t.Fatalf("context %v", got)
	}
}
