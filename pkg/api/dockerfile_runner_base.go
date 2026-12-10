package api

import "strings"

// DockerfileRunnerBaseArgPrefix starts the build arguments the builder fills
// with a Gregale runner base reference (ADR-20261206194000 §2). A Dockerfile
// that declares ARG GREGALE_RUNNER_NODE22 before its first FROM can build
// FROM ${GREGALE_RUNNER_NODE22}; its app layer then holds only what it adds
// above that base.
const DockerfileRunnerBaseArgPrefix = "GREGALE_RUNNER_"

// DockerfileRunnerBaseArg returns the build argument naming runtime's runner
// base, e.g. "node22" -> "GREGALE_RUNNER_NODE22".
func DockerfileRunnerBaseArg(runtime string) string {
	return DockerfileRunnerBaseArgPrefix + strings.ToUpper(runtime)
}

// IsDockerfileRunnerBaseArg reports a build argument name the builder
// reserves. Customers cannot set one; the match ignores case so a near-miss
// spelling cannot shadow the platform's value either.
func IsDockerfileRunnerBaseArg(name string) bool {
	return strings.HasPrefix(strings.ToUpper(name), DockerfileRunnerBaseArgPrefix)
}
