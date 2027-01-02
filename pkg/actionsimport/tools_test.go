package actionsimport_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeTools stands in for what a sandbox has: node 22, and a uv that makes the
// directories that the real one makes.
func fakeTools(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, script := range map[string]string{
		"node": `case $1 in -p) echo 22 ;; *) echo v22.0.0 ;; esac`,
		"uv": `echo "uv $*"
for last; do :; done
case $1 in
venv)
  mkdir -p "$last/bin"; printf '#!/bin/sh\necho python from venv\n' >"$last/bin/python"; chmod +x "$last/bin/python" ;;
pip)
  while [ "$1" != --target ]; do shift; done
  mkdir -p "$2/nodejs_wheel/bin" "$2/nodejs_wheel/lib/node_modules/npm/bin"
  printf '#!/bin/sh\necho other node\n' >"$2/nodejs_wheel/bin/node"; chmod +x "$2/nodejs_wheel/bin/node"
  printf '#!/bin/sh\necho other npm\n' >"$2/nodejs_wheel/lib/node_modules/npm/bin/npm-cli.js"
  echo broken >"$2/nodejs_wheel/bin/npm" ;;
esac`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/bash\n"+script+"\n"), 0o755); err != nil { //nolint:gosec // The test runs it.
			t.Fatal(err)
		}
	}
	return "PATH=" + dir + ":" + os.Getenv("PATH")
}

func TestToolVersions(t *testing.T) {
	path := fakeTools(t)
	for name, tc := range map[string]struct {
		uses, run string
		want      []string // in what the job prints
		fails     bool
	}{
		"node":             {"setup-node@v4, with: {node-version: 24.1.0}", "node; npm", []string{"nodejs-wheel==24.*", "other node\nother npm"}, false},
		"node matrix":      {"setup-node@v4, with: {node-version: '${{ matrix.v }}'}", "node", []string{"nodejs-wheel==20.*", "other node"}, false},
		"node file":        {"setup-node@v4, with: {node-version-file: .nvmrc}", "node", []string{"nodejs-wheel==23.*", "other node"}, false},
		"node file, alias": {"setup-node@v4, with: {node-version-file: .node-version}", "node", []string{`Give Node.js as a number, such as 24, not "lts/iron"`}, true},
		"python":           {"setup-python@v5, with: {python-version: 3.10}", "python", []string{"--seed --python 3.10 ", "python from venv"}, false},
		"python exact":     {"setup-python@v5, with: {python-version: 3.12.4}", "python", []string{"--python 3.12 "}, false},
		"python any minor": {"setup-python@v5, with: {python-version: 3.x}", "python", []string{"--python 3 "}, false},
		"python range":     {"setup-python@v5, with: {python-version: '>=3.10.2'}", "python", []string{"--python >=3.10.2 "}, false},
		"python file":      {"setup-python@v5, with: {python-version-file: pyproject.toml}", "python", []string{"--python >=3.11 "}, false},
		"python own file":  {"setup-python@v5, with: {python-version-file: web/.python-version}", "python", []string{"--python 3.11 "}, false},
		"python default":   {"setup-python@v5", "python", []string{"--python 3.9 "}, false},
		"home directory":   {"setup-python@v5, with: {python-version: 3}", "python; echo $PATH", []string{"/.setup/python/bin:"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := convert(t, `
on: push
defaults: {run: {working-directory: web}}
jobs:
  a:
    strategy: {matrix: {v: [20]}}
    steps:
      - run: mkdir -p web; printf 'v23.1\r\n' > .nvmrc; echo lts/iron > .node-version
        working-directory: .
      - run: printf '# ours\r\n3.9.18\r\n' > .python-version; echo 3.11.9 > web/.python-version; printf '[project]\nrequires-python = ">=3.11"\n' > pyproject.toml
        working-directory: .
      - {uses: actions/`+tc.uses+`}
      - run: `+tc.run+`
`, "")
			if len(r.Spec.Steps) != 4 {
				t.Fatalf("steps %d, notes %q", len(r.Spec.Steps), r.Notes)
			}
			out, err := runSteps(t, r, path, "MATRIX_V=20")
			if (err != nil) != tc.fails {
				t.Fatalf("%v:\n%s", err, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("no %q in:\n%s", want, out)
				}
			}
		})
	}
}

func TestToolVersionsLeftOut(t *testing.T) {
	for uses, want := range map[string]string{
		"setup-node@v4": "",
		"setup-node@v4, with: {node-version: 22.x}":                                           "",
		"setup-node@v4, with: {node-version: 18}":                                             `Node.js "18" is not available`,
		"setup-node@v4, with: {node-version: lts/*}":                                          `Node.js "lts/*" is not available`,
		"setup-node@v4, with: {node-version-file: package.json}":                              "does not read a version from package.json",
		"setup-node@v4, with: {node-version: '${{ inputs.node }}'}":                           "is left out",
		"setup-python@v5, with: {python-version-file: api/runtime.txt}":                       "does not read a version from api/runtime.txt",
		"setup-python@v5, with: {python-version: \"3.11\\n3.12\"}":                            "installs several versions",
		"setup-python@v5, with: {python-version: pypy3.10}":                                   `Python "pypy3.10" is not available`,
		"setup-python@v5, with: {python-version: 3.15-dev}":                                   `Python "3.15-dev" is not available`,
		"setup-node@v4, with: {node-version: 22, registry-url: 'https://registry.npmjs.org'}": "registry-url is not converted",
		"setup-node@v4, with: {registry-url: 'https://registry.npmjs.org'}":                   "registry-url is not converted",
	} {
		r := convert(t, "on: workflow_dispatch\njobs:\n  a:\n    steps:\n      - {uses: actions/"+uses+"}\n      - run: make\n", "")
		if len(r.Spec.Steps) != 1 || (want == "") != (len(r.Notes) == 0) || want != "" && (len(r.Notes) != 1 || !hasNote(r, want)) {
			t.Errorf("%s: steps %d, notes %q", uses, len(r.Spec.Steps), r.Notes)
		}
	}
}

func TestToolVersionsOfAMatrix(t *testing.T) {
	r := convert(t, `
on: pull_request
jobs:
  a:
    strategy: {matrix: {node: [18, 20, 22], py: [3.12.4, pypy3.10, 3.13]}}
    steps:
      - {uses: actions/setup-node@v4, with: {node-version: "${{ matrix.node }}"}}
      - {uses: actions/setup-python@v5, with: {python-version: "${{ matrix.py }}"}}
`, "")
	for _, want := range []string{"Node.js 18 is not available", "Python pypy3.10 is not available", "newest Python 3.12, not 3.12.4"} {
		if !hasNote(r, want) {
			t.Errorf("no note %q in %q", want, r.Notes)
		}
	}
	if len(r.Spec.Steps) != 2 || len(r.Notes) != 4 {
		t.Errorf("steps %d, notes %q", len(r.Spec.Steps), r.Notes)
	}
}
