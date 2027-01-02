package agentcode

import (
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// EntryFile is the generated entry in the build folder.
const EntryFile = ".gregale-agent-entry.mjs"

// yarnConfig marks a project of Yarn 2 or later, whose flags differ.
const yarnConfig = ".yarnrc.yml"

// installs are the lockfiles a project can have and what installs exactly
// their packages, by precedence.
var installs = []struct{ lockfile, command string }{
	{"npm-shrinkwrap.json", "npm ci"},
	{"package-lock.json", "npm ci"},
	{"pnpm-lock.yaml", "corepack enable && pnpm install --frozen-lockfile"},
	{"yarn.lock", "corepack enable && yarn install --frozen-lockfile"},
	{"bun.lock", "npx --yes bun@1 install --frozen-lockfile"},
	{"bun.lockb", "npx --yes bun@1 install --frozen-lockfile"},
}

// installCommand installs the packages of a folder that has the named files
// at its root; false when it has no lockfile.
func installCommand(has func(name string) bool) (string, bool) {
	for _, i := range installs {
		if !has(i.lockfile) {
			continue
		}
		if i.lockfile == "yarn.lock" && has(yarnConfig) {
			return "corepack enable && yarn install --immutable", true
		}
		return i.command, true
	}
	return "", false
}

// Lockfiles are the names of the lockfiles a build accepts.
func Lockfiles() []string {
	names := make([]string, len(installs))
	for i := range installs {
		names[i] = installs[i].lockfile
	}
	return slices.Clip(names)
}

// Dockerfile builds the image of an agent from its package's folder, which
// has has(name) files at its root and EntryFile; false without a lockfile.
// Reading the settings runs the agent's code, so that step has no network.
func Dockerfile(has func(name string) bool) (string, bool) {
	install, ok := installCommand(has)
	if !ok {
		return "", false
	}
	args := BundleArgs("/out/agent.mjs")
	for i := range args {
		args[i] = "'" + args[i] + "'" // none has a single quote
	}
	return fmt.Sprintf(`FROM %[1]s AS build
ENV CI=1 COREPACK_ENABLE_DOWNLOAD_PROMPT=0
WORKDIR /src
COPY . .
RUN %[2]s
RUN mkdir /out && npx --yes %[3]s %[4]s < %[5]s 2> /tmp/bundle.log || { cat /tmp/bundle.log >&2; \
  if grep -q '"\.node" files' /tmp/bundle.log; then echo "Packages with native code do not work in hosted agents yet; use one without native code" >&2; fi; exit 1; }
RUN --network=none timeout %[6]d node /out/agent.mjs definition > /out/definition.json || { code=$?; \
  if [ $code = 124 ]; then echo "The agent took more than %[6]d seconds to import; connect and load data inside a tool, not at the top of the file" >&2; \
  else echo "The agent's file cannot be imported without a network and secrets; use them inside a tool, not at the top of the file" >&2; fi; exit 1; }

FROM %[1]s
COPY --from=build /out/ %[7]s/
CMD ["node", "%[8]s"]
`, NodeImage, install, BundlerPackage, strings.Join(args, " "), EntryFile, api.AgentDefinitionReadSec, imageDir, BundlePath), true
}
