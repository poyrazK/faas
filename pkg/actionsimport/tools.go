package actionsimport

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A default sandbox reaches package registries, and not nodejs.org. So both
// scripts install from PyPI and from uv's own Python builds.

// nodeScript puts another Node.js first in PATH. The package holds npm's
// commands as copies that cannot find their modules, so it links them again.
const nodeScript = `major=${SETUP_VERSION#v} major=${major%%.*}
case $major in
'' | *[!0-9]*) echo "Give Node.js as a number, such as 24, not \"$SETUP_VERSION\"" >&2; exit 1 ;;
esac
if [ "$(node -p 'process.versions.node.split(".")[0]')" != "$major" ]; then
  command -v uv >/dev/null || sudo apk add -q uv
  dir=$RUNNER_TEMP/node-$major
  uv pip install -q --python python3 --target "$dir" "nodejs-wheel==$major.*"
  bin=$dir/nodejs_wheel/bin modules=$dir/nodejs_wheel/lib/node_modules
  for tool in npm/bin/npm-cli.js npm/bin/npx-cli.js corepack/dist/corepack.js; do
    [ -f "$modules/$tool" ] || continue
    name=${tool##*/} name=${name%.js}
    chmod +x "$modules/$tool"
    ln -sf "$modules/$tool" "$bin/${name%-cli}"
  done
  echo "$bin" >>"$GITHUB_PATH"
  PATH=$bin:$PATH
fi
node --version
`

// pythonScript makes a virtual environment, so that pip may install into it.
// Without a version uv reads .python-version and pyproject.toml.
const pythonScript = `case $SETUP_VERSION in
*[!0-9.x]*) ;;
*.*.*) SETUP_VERSION=${SETUP_VERSION%.*} ;;
esac
SETUP_VERSION=${SETUP_VERSION%.x}
command -v uv >/dev/null || sudo apk add -q uv
dir=$RUNNER_TEMP/python
uv venv -q --clear --seed ${SETUP_VERSION:+--python "$SETUP_VERSION"} "$dir"
echo "$dir/bin" >>"$GITHUB_PATH"
"$dir/bin/python" --version
`

var exactVersion = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)

// setupNode installs the Node.js that a step asks for.
func (c *converter) setupNode(i int, label string, s step) {
	version, prefix := strings.TrimSpace(string(s.With["node-version"])), ""
	if file := string(s.With["node-version-file"]); version == "" && file != "" {
		if name := path.Base(file); name != ".nvmrc" && name != ".node-version" || strings.Contains(file, "${{") {
			c.note("%s is left out, because the import does not read a version from %s. The default sandbox has Node.js %s", label, file, builtInNodeMajor)
			return
		}
		prefix = "SETUP_VERSION=$(tr -d ' \\r\\n' <" + singleQuote(inRepository(file)) + ")\n"
	}
	major, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), ".")
	which := "a Node.js other than " + builtInNodeMajor
	if prefix == "" && !strings.Contains(version, "${{") {
		n, err := strconv.Atoi(major)
		switch {
		case version == "" || major == builtInNodeMajor:
			c.noToolCache(label, s)
			return
		case err != nil:
			c.note("%s is left out, because its version %q is not a number. The default sandbox has Node.js %s", label, version, builtInNodeMajor)
			return
		case n < 20 || n == 21:
			c.note("%s is left out, because Node.js %d is not available. The default sandbox has Node.js %s. For another version, use a template", label, n, builtInNodeMajor)
			return
		}
		which = "Node.js " + major
	}
	if !c.setup(i, label, s, "Set up Node.js", version, prefix+nodeScript) {
		return
	}
	c.note("%s: %s %s", label, which, nodeSource)
	if s.With["registry-url"] != "" {
		c.note("%s: registry-url is not converted. Write the registry and its token to .npmrc in a step", label)
	}
	c.noToolCache(label, s)
}

const nodeSource = "comes from the PyPI package nodejs-wheel, as the newest release of its major version. It has 20, and 22 and later"

// setupPython installs the Python that a step asks for.
func (c *converter) setupPython(i int, label string, s step) {
	version := strings.TrimSpace(string(s.With["python-version"]))
	file := string(s.With["python-version-file"])
	if version == "" && file != "" && !slices.Contains([]string{".python-version", "pyproject.toml"}, path.Clean(inRepository(file))) {
		c.note("%s is left out, because the import does not read a version from %s. The default sandbox has the Python 3 of Alpine Linux", label, file)
		return
	}
	if strings.Contains(version, "\n") {
		c.note("%s is left out, because it installs several versions. Use a matrix, or install each with \"uv python install\"", label)
		return
	}
	if !c.setup(i, label, s, "Set up Python", version, pythonScript) {
		return
	}
	if exactVersion.MatchString(version) {
		c.note("%s: the job uses the newest Python %s, not %s", label, version[:strings.LastIndex(version, ".")], version)
	}
	c.noToolCache(label, s)
}

func (c *converter) noToolCache(label string, s step) {
	if s.With["cache"] != "" {
		c.note("%s: its %s cache is not converted. To cache dependencies, add \"cache\" with directories inside the repository", label, s.With["cache"])
	}
}

// setup converts an action into a step that runs script, with the action's
// own condition. It says whether the job has the step.
func (c *converter) setup(i int, label string, s step, name, version, script string) bool {
	before := len(c.Spec.Steps)
	if s.Name != "" {
		name = s.Name
	}
	c.convertRun(i, label, step{ID: s.ID, Name: name, If: s.If, Run: script, Shell: "bash", WorkingDirectory: ".",
		Env: map[string]scalar{"SETUP_VERSION": scalar(version)}, ContinueOnError: s.ContinueOnError, TimeoutMinutes: s.TimeoutMinutes})
	return len(c.Spec.Steps) > before
}
