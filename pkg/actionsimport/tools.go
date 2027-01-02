package actionsimport

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A default sandbox reaches package registries, and not nodejs.org. So both
// scripts install from PyPI and from uv's own Python builds. They install into
// the home directory: /tmp is small and takes the sandbox's memory.

// nodeScript puts another Node.js first in PATH. The package holds npm's
// commands as copies that cannot find their modules, so it links them again.
const nodeScript = `major=${SETUP_VERSION#v} major=${major%%.*}
case $major in
'' | *[!0-9]*) echo "Give Node.js as a number, such as 24, not \"$SETUP_VERSION\"" >&2; exit 1 ;;
esac
if [ "$(node -p 'process.versions.node.split(".")[0]')" != "$major" ]; then
  command -v uv >/dev/null || sudo apk add -q uv
  dir=$HOME/.setup/node-$major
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
// Without a version it takes the one in .python-version, as GitHub does.
const pythonScript = `if [ -z "$SETUP_VERSION" ] && [ -f .python-version ]; then
  SETUP_VERSION=$(sed -n '/^[^#]/{s/[[:space:]]//g;p;q;}' .python-version)
fi
case $SETUP_VERSION in
*[!0-9.x]*) ;;
*.*.*) SETUP_VERSION=${SETUP_VERSION%.*} ;;
esac
SETUP_VERSION=${SETUP_VERSION%.x}
command -v uv >/dev/null || sudo apk add -q uv
dir=$HOME/.setup/python
uv venv -q --clear --seed ${SETUP_VERSION:+--python "$SETUP_VERSION"} "$dir"
echo "$dir/bin" >>"$GITHUB_PATH"
"$dir/bin/python" --version
`

// pyprojectVersion reads the versions that a project supports.
const pyprojectVersion = `SETUP_VERSION=$(python3 -c 'import sys, tomllib
print(tomllib.load(open(sys.argv[1], "rb")).get("project", {}).get("requires-python", ""))' %s)
`

var (
	exactVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	// plainPython is a version or a range, and not PyPy or a preview.
	plainPython = regexp.MustCompile(`^\d+(\.(\d+|x)){0,2}$|^[<>=~!][<>=~!,.*0-9 ]+$`)
	matrixValue = regexp.MustCompile(`^\$\{\{\s*matrix\.([A-Za-z0-9_-]+)\s*\}\}$`)
)

// versions returns what a version setting can be: the values of a matrix key,
// or itself. An expression that it cannot follow gives nothing.
func (c *converter) versions(setting string) []string {
	if m := matrixValue.FindStringSubmatch(setting); m != nil {
		return c.matrixValues[m[1]]
	}
	if setting == "" || strings.Contains(setting, "${{") {
		return nil
	}
	return []string{setting}
}

func hasNode(version string) bool {
	major, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), ".")
	n, err := strconv.Atoi(major)
	return err == nil && n >= 20 && n != 21
}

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
	defer c.nodeExtras(label, s)
	major, _, _ := strings.Cut(strings.TrimPrefix(version, "v"), ".")
	if prefix == "" && (version == "" || major == builtInNodeMajor) {
		return
	}
	missing := slices.DeleteFunc(slices.Clone(c.versions(version)), hasNode)
	if slices.Contains(missing, version) {
		c.note("%s is left out, because Node.js %q is not available. The default sandbox has Node.js %s. Give a number such as 24, or use a template", label, version, builtInNodeMajor)
		return
	}
	if !c.setup(i, label, s, "Set up Node.js", version, prefix+nodeScript) {
		return
	}
	which := "Node.js " + major
	if prefix != "" || strings.Contains(version, "${{") {
		which = "a Node.js other than " + builtInNodeMajor
	}
	c.note("%s: %s %s", label, which, nodeSource)
	c.noteMissing(label, "Node.js", missing)
}

// nodeExtras notes the settings that do not depend on the version.
func (c *converter) nodeExtras(label string, s step) {
	if s.With["registry-url"] != "" {
		c.note("%s: registry-url is not converted, and with it the login of npm publish. Write the registry and its token to .npmrc in a step", label)
	}
	c.noToolCache(label, s)
}

// noteMissing warns of matrix values whose jobs will fail.
func (c *converter) noteMissing(label, tool string, missing []string) {
	if len(missing) > 0 {
		c.note("%s: %s %s is not available, so a job with that value of the matrix fails. Take it out of the matrix, or use a template", label, tool, strings.Join(missing, ", "))
	}
}

const nodeSource = "comes from the PyPI package nodejs-wheel, as the newest release of its major version. It has 20, and 22 and later"

// setupPython installs the Python that a step asks for.
func (c *converter) setupPython(i int, label string, s step) {
	version, prefix := strings.TrimSpace(string(s.With["python-version"])), ""
	if file := string(s.With["python-version-file"]); version == "" && file != "" {
		quoted := singleQuote(inRepository(file))
		switch name := path.Base(file); {
		case strings.Contains(file, "${{") || name != ".python-version" && name != "pyproject.toml":
			c.note("%s is left out, because the import does not read a version from %s. The default sandbox has the Python 3 of Alpine Linux", label, file)
			return
		case name == "pyproject.toml":
			prefix = fmt.Sprintf(pyprojectVersion, quoted)
		default:
			prefix = "SETUP_VERSION=$(sed -n '/^[^#]/{s/[[:space:]]//g;p;q;}' " + quoted + ")\n"
		}
	}
	if strings.Contains(version, "\n") {
		c.note("%s is left out, because it installs several versions. Use a matrix, or install each with \"uv python install\"", label)
		return
	}
	missing := slices.DeleteFunc(slices.Clone(c.versions(version)), plainPython.MatchString)
	if slices.Contains(missing, version) {
		c.note("%s is left out, because Python %q is not available. The default sandbox has the Python 3 of Alpine Linux. Give a version such as 3.13, or use a template", label, version)
		return
	}
	if !c.setup(i, label, s, "Set up Python", version, prefix+pythonScript) {
		return
	}
	for _, v := range c.versions(version) {
		if exactVersion.MatchString(v) {
			c.note("%s: the job uses the newest Python %s, not %s", label, v[:strings.LastIndex(v, ".")], v)
		}
	}
	c.noteMissing(label, "Python", missing)
	c.noToolCache(label, s)
}

func (c *converter) noToolCache(label string, s step) {
	if s.With["cache"] != "" {
		c.note("%s: its %s cache is not converted. To cache dependencies, add \"cache\" with directories inside the repository", label, s.With["cache"])
	}
}

// setup converts an action into a step that runs script, with the action's
// own condition. It says whether the job has the step, and not a stand-in.
func (c *converter) setup(i int, label string, s step, name, version, script string) bool {
	before := len(c.Spec.Steps) - c.standIns
	if s.Name != "" {
		name = s.Name
	}
	c.convertRun(i, label, step{ID: s.ID, Name: name, If: s.If, Run: script, Shell: "bash", WorkingDirectory: ".",
		Env: map[string]scalar{"SETUP_VERSION": scalar(version)}, ContinueOnError: s.ContinueOnError, TimeoutMinutes: s.TimeoutMinutes})
	return len(c.Spec.Steps)-c.standIns > before
}
