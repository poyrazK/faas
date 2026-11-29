package sharedruntime

import (
	"encoding/json"
	"strings"
)

// Nitro server output (ADR-20261129100000). `nuxt build` (and other
// frameworks built on Nitro, such as SolidStart and TanStack Start with the
// node-server preset) writes a self-contained server to .output: the server
// bundles the dependencies it needs under .output/server/node_modules. A
// Nuxt 4 starter's full /app needs about 377 MB of image, over the Free
// plan's 256 MB app layer; with only .output it needs about 66 MB, most of
// it guest-init and headroom. imaged ships only
// .output when the full /app is over the plan's cap and the app starts the
// Nitro server the way Railpack plans it.

// NitroServer is the Nitro server's tar path in an app layer.
const NitroServer = "app/.output/server/index.mjs"

// NitroOutputPrefix is the tar path of the Nitro output tree.
const NitroOutputPrefix = "app/.output"

// NitroOutputStart runs the Nitro server on the runner base's Node. The
// server resolves its files from its own location, and reads PORT and
// HOST (or NITRO_PORT and NITRO_HOST).
var NitroOutputStart = []string{"/bin/sh", "-c", "exec node /app/.output/server/index.mjs"}

// NitroBuildInfo is the build info Nitro writes beside its output.
const NitroBuildInfo = "app/.output/nitro.json"

// NitroNodeServer reports whether nitroJSON, the output's nitro.json, names
// a preset whose index.mjs is a Node server that listens on PORT. Nitro
// picks its preset from the build's runtime: a build run under Bun gets the
// bun preset, whose server calls Bun.serve and cannot run on the runner
// base's Node; node-middleware and serverless presets do not listen at all.
func NitroNodeServer(nitroJSON []byte) bool {
	var info struct {
		Preset string `json:"preset"`
	}
	if json.Unmarshal(nitroJSON, &info) != nil {
		return false
	}
	switch strings.ReplaceAll(info.Preset, "_", "-") {
	case "node-server", "node-cluster":
		return true
	}
	return false
}

// nitroServerCommand reports whether command runs the Nitro server: what
// Railpack plans for a Nuxt app without a start script, and what Nuxt's
// deployment docs give for a start script.
func nitroServerCommand(command string) bool {
	fields := strings.Fields(command)
	if len(fields) != 2 || fields[0] != "node" {
		return false
	}
	switch fields[1] {
	case ".output/server/index.mjs", "./.output/server/index.mjs", "/app/.output/server/index.mjs":
		return true
	}
	return false
}

// NitroStart reports whether command starts the Nitro server: the command
// itself, or a package manager running a start script that is that command
// with no npm lifecycle hooks around it. Other scripts, arguments and hooks
// keep the app's own start and all of /app.
func NitroStart(command string, packageJSON []byte) bool {
	if nitroServerCommand(command) {
		return true
	}
	fields := strings.Fields(command)
	if len(fields) < 2 {
		return false
	}
	switch fields[0] {
	case "npm", "pnpm", "yarn", "bun":
	default:
		return false
	}
	start := len(fields) == 2 && fields[1] == "start" ||
		len(fields) == 3 && (fields[1] == "run" || fields[1] == "run-script") && fields[2] == "start"
	if !start {
		return false
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(packageJSON, &pkg) != nil {
		return false
	}
	return pkg.Scripts["prestart"] == "" && pkg.Scripts["poststart"] == "" && nitroServerCommand(pkg.Scripts["start"])
}
