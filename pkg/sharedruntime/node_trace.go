package sharedruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
)

// Node dependency trace (ADR-20261130205742). Railpack installs every
// dependency of a Node app, build tools included, and the app ships all of
// node_modules. After the app's build, the builder traces the files the
// app's start and release commands load (@vercel/nft, bundled into
// nodetrace/trace.cjs) and writes the list to NodeTraceList; imaged keeps
// only those node_modules files.

// NodeTraceEnv turns the trace off on a builder node when "0". On by
// default.
const NodeTraceEnv = "FAAS_NODE_TRACE"

// NodeTraceEnabled reports whether a builder node traces Node apps, given
// its value of NodeTraceEnv.
func NodeTraceEnabled(value string) bool { return value != "0" }

const (
	nodeTraceScriptAsset   = "gregale-node-trace"
	nodeTraceCommandsAsset = "gregale-node-trace-commands"
	// The script and its input go to /tmp, which no deploy input includes.
	nodeTraceScriptPath   = "/tmp/gregale-node-trace.cjs"
	nodeTraceCommandsPath = "/tmp/gregale-node-trace-commands.json"
	// nodeTraceListPath is where the trace writes the list in the build. The
	// deploy copies /app from the build step, so it reaches the artifact.
	nodeTraceListPath = "/app/.gregale-node-trace.json"
)

// NodeTraceList is the list's tar path in a build artifact.
const NodeTraceList = "app/.gregale-node-trace.json"

// NodeTraceMaxListBytes bounds the list imaged reads: a large app's list is
// under 1 MB (epic-stack: 9,682 paths).
const NodeTraceMaxListBytes = 8 << 20

// ErrNoNodeTrace reports a plan or app the trace does not apply to.
var ErrNoNodeTrace = errors.New("node dependency trace does not apply")

// nodeTraceCommands is the trace script's input.
type nodeTraceCommands struct {
	Commands []string `json:"commands"`
	Out      string   `json:"out"`
}

// NodeTraceCommands returns the commands a trace covers, in the order the
// list records them: the start command, then the release command when the
// deployment has one.
func NodeTraceCommands(start, release string) []string {
	commands := []string{strings.TrimSpace(start)}
	if release = strings.TrimSpace(release); release != "" {
		commands = append(commands, release)
	}
	return commands
}

// CommandLine is the text of a command as the trace and imaged compare it:
// a shell-form `sh -c <command>` is its command, exec form its words joined
// by spaces.
func CommandLine(argv []string) string {
	if len(argv) == 3 && argv[1] == "-c" {
		switch path.Base(argv[0]) {
		case "sh", "bash":
			return strings.TrimSpace(argv[2])
		}
	}
	return strings.TrimSpace(strings.Join(argv, " "))
}

// StampNodeTrace rewrites a Railpack plan so its build step ends by tracing
// the files the app's commands load. script is the trace (nodetrace.Script,
// which builderd sends in the build manifest). start is the app's own start command,
// or "" for the one Railpack planned; release is the deployment's release
// command or "". Apps that ship a traced or bundled tree already (Next.js
// standalone, Nitro output) or start through Bun return ErrNoNodeTrace, as
// does a plan without a start command or a build step. The trace step never
// fails the build: when it cannot resolve the commands it writes no list
// and the app ships whole.
func StampNodeTrace(planJSON, packageJSON []byte, script, start, release string) ([]byte, error) {
	if script == "" {
		return nil, ErrNoNodeTrace
	}
	var plan map[string]any
	if err := json.Unmarshal(planJSON, &plan); err != nil || plan == nil {
		return nil, errors.New("invalid Railpack plan")
	}
	deploy, _ := plan["deploy"].(map[string]any)
	if deploy == nil {
		return nil, errors.New("invalid Railpack deployment")
	}
	if strings.TrimSpace(start) == "" {
		start, _ = deploy["startCommand"].(string)
	}
	start = strings.TrimSpace(start)
	if start == "" || NextStart(start, packageJSON) || NitroStart(start, packageJSON) ||
		UsesBun(start) || StartReachesBun(start, packageJSON) {
		return nil, ErrNoNodeTrace
	}
	var build map[string]any
	steps, _ := plan["steps"].([]any)
	for _, raw := range steps {
		if step, ok := raw.(map[string]any); ok && step["name"] == "build" {
			build = step
			break
		}
	}
	if build == nil {
		return nil, ErrNoNodeTrace
	}
	// An app without a build script gets a build step with no commands: it
	// only lays the source over the install.
	commands, ok := build["commands"].([]any)
	if !ok && build["commands"] != nil {
		return nil, errors.New("invalid Railpack build commands")
	}
	assets, err := objectField(build, "assets")
	if err != nil {
		return nil, err
	}
	if _, stamped := assets[nodeTraceScriptAsset]; stamped {
		return nil, ErrNoNodeTrace
	}
	input, err := json.Marshal(nodeTraceCommands{Commands: NodeTraceCommands(start, release), Out: nodeTraceListPath})
	if err != nil {
		return nil, fmt.Errorf("encode trace commands: %w", err)
	}
	assets[nodeTraceScriptAsset] = script
	assets[nodeTraceCommandsAsset] = string(input)
	build["commands"] = append(commands,
		map[string]any{"customName": "write the dependency trace", "name": nodeTraceScriptAsset, "path": nodeTraceScriptPath},
		map[string]any{"customName": "write the commands to trace", "name": nodeTraceCommandsAsset, "path": nodeTraceCommandsPath},
		// A list left by an earlier build of the same source would describe
		// other dependencies; remove it before tracing.
		map[string]any{
			"customName": "list the node_modules files the app loads",
			"cmd":        "sh -c 'rm -f " + nodeTraceListPath + "; node " + nodeTraceScriptPath + " " + nodeTraceCommandsPath + " || true'",
		},
	)
	return json.Marshal(plan)
}

// NodeTrace is a build's dependency list.
type NodeTrace struct {
	// Commands are the commands the build traced (NodeTraceCommands).
	Commands []string `json:"commands"`
	// Keep are the node_modules paths to keep, relative to /app: files, and
	// directories (ending in "/") kept whole.
	Keep []string `json:"keep"`
}

// ParseNodeTrace reads a list the trace wrote. It refuses a list with an
// unknown version, no commands, or a path that is not under node_modules.
func ParseNodeTrace(data []byte) (NodeTrace, error) {
	var raw struct {
		Version int `json:"version"`
		NodeTrace
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return NodeTrace{}, fmt.Errorf("parse dependency list: %w", err)
	}
	if raw.Version != 1 {
		return NodeTrace{}, fmt.Errorf("dependency list version %d", raw.Version)
	}
	if len(raw.Commands) == 0 {
		return NodeTrace{}, errors.New("dependency list names no commands")
	}
	for _, p := range raw.Keep {
		clean := path.Clean(p)
		if strings.HasSuffix(p, "/") {
			clean += "/"
		}
		if clean != p || !strings.HasPrefix(p, "node_modules/") || strings.Contains(p, "/../") {
			return NodeTrace{}, fmt.Errorf("dependency list path %q", p)
		}
	}
	return raw.NodeTrace, nil
}

// Covers reports whether the build traced exactly the commands a
// deployment runs.
func (t NodeTrace) Covers(commands []string) bool {
	if len(t.Commands) != len(commands) {
		return false
	}
	for i := range commands {
		if t.Commands[i] != commands[i] {
			return false
		}
	}
	return true
}

// Keeper returns whether an /app entry (a tar name such as
// "app/node_modules/x/index.js") stays in the app layer: everything outside
// node_modules, node_modules/.bin, the listed paths, and the directories
// above them. The list itself is dropped.
func (t NodeTrace) Keeper() func(name string) bool {
	files := make(map[string]bool, len(t.Keep))
	dirs := map[string]bool{"app/node_modules": true}
	var trees []string
	for _, p := range t.Keep {
		full := "app/" + strings.TrimSuffix(p, "/")
		if strings.HasSuffix(p, "/") {
			trees = append(trees, full+"/")
		}
		files[full] = true
		for d := path.Dir(full); d != "app" && d != "." && !dirs[d]; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	return func(name string) bool {
		name = path.Clean(name)
		switch {
		case name == NodeTraceList:
			return false
		case name != "app/node_modules" && !strings.HasPrefix(name, "app/node_modules/"):
			return true
		case files[name] || dirs[name]:
			return true
		case name == "app/node_modules/.bin" || strings.HasPrefix(name, "app/node_modules/.bin/"):
			return true
		}
		for _, tree := range trees {
			if strings.HasPrefix(name, tree) {
				return true
			}
		}
		return false
	}
}
