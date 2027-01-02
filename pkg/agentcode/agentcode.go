// Package agentcode turns an agent written in TypeScript into the one file
// that runs it (ADR-20261226200000 §3). The server's builds and the CLI use
// the same entry, bundler and flags, so an agent that works locally builds.
package agentcode

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

const (
	// BundlerPackage is the bundler and its version, as npx takes it.
	BundlerPackage = "esbuild@0.25.12"
	// NodeImage runs the bundle.
	NodeImage = "node:24-bookworm-slim"
	// BundlePath and DefinitionPath are where an image has the bundle and the
	// agent's settings.
	BundlePath     = imageDir + "/agent.mjs"
	DefinitionPath = imageDir + "/definition.json"
	imageDir       = "/opt/gregale-agent"
	// PromptTemplate gives the runner a run's prompt as it is; the inputs are
	// in a file of their own.
	PromptTemplate = "{{prompt}}"
	// NotesFile is where the runner finds what a run is told beside its prompt,
	// under /input.
	NotesFile = "notes.txt"
	// InputDirEnv and WorkDirEnv replace /input and /work outside a run.
	InputDirEnv = "GREGALE_AGENT_INPUT_DIR"
	WorkDirEnv  = "GREGALE_AGENT_WORK_DIR"
	// hostModule is the SDK's program around an agent.
	hostModule = "@gregale/sdk-node/preview/agents/host"
	// nodeTarget is the oldest syntax the bundle uses.
	nodeTarget = "node22"
	// Packages in CommonJS call require, which a module does not have.
	requireBanner = `import { createRequire as __gregaleRequire } from "node:module"; const require = __gregaleRequire(import.meta.url);`
)

// extensions are the files an agent can be written in.
var extensions = []string{".ts", ".mts", ".js", ".mjs"}

// ValidFile accepts a clean relative path of a TypeScript or JavaScript file.
func ValidFile(file string) error {
	switch {
	case file == "":
		return errors.New("is required: the path of the agent's TypeScript file")
	case strings.ContainsAny(file, "\\\x00\r\n") || path.IsAbs(file) || path.Clean(file) != file || strings.HasPrefix(file, "../"):
		return fmt.Errorf("%q must be a relative path inside the project, without . or .. parts", file)
	case !slices.Contains(extensions, path.Ext(file)):
		return fmt.Errorf("%q must be a %s file", file, strings.Join(extensions, ", "))
	}
	return nil
}

// Entry is the source the bundler reads from its standard input, for the
// agent in file, which is relative to the package's folder.
func Entry(file string) string {
	quoted, err := json.Marshal("./" + file)
	if err != nil {
		panic(err) // a string always encodes
	}
	return fmt.Sprintf("import agent from %s;\nimport { hostAgent } from %q;\nhostAgent(agent);\n", quoted, hostModule)
}

// RunCommand runs the agent once in its image.
func RunCommand() []string { return []string{"node", BundlePath, "run"} }

// BundleArgs are the bundler's arguments, run in the package's folder.
func BundleArgs(out string) []string {
	return []string{"--bundle", "--platform=node", "--format=esm", "--target=" + nodeTarget,
		"--log-level=warning", "--banner:js=" + requireBanner, "--outfile=" + out}
}
