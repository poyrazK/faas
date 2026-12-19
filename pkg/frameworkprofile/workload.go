package frameworkprofile

import "slices"

// serverFrameworks are the HTTP server frameworks whose start command
// Analyze infers from the source itself. Dockerfile (oci) and undetected
// trees are excluded: their command is not inferred.
var serverFrameworks = []string{
	"fastapi", "django", "flask",
	"express", "hono", "fastify", "nestjs", "node",
	"go-net-http", "gin",
}

// IsFastAPI accepts only FastAPI workloads.
func IsFastAPI(framework string) bool { return framework == "fastapi" }

// IsServerFramework accepts every framework in serverFrameworks.
func IsServerFramework(framework string) bool { return slices.Contains(serverFrameworks, framework) }

// ConfidentWorkload reports whether p is a framework accept allows with a
// start command that was inferred, configured or pinned, never a fallback
// guess. A guessed entrypoint would deploy and then fail its first request.
func ConfidentWorkload(p Profile, accept func(framework string) bool) bool {
	if !accept(p.Framework) || p.StartCommand == "" {
		return false
	}
	return !slices.ContainsFunc(p.Warnings, func(w Warning) bool {
		return w.Code == "entrypoint_guess" || w.Code == "missing_start_command"
	})
}

// StartCommandHint names where to declare a start command for p's language
// when Analyze could only guess it or found none. Empty when p is not a
// server framework.
func StartCommandHint(p Profile) string {
	switch p.Framework {
	case "fastapi", "django", "flask", "python":
		return "set the start command in gregale.yaml (hosting.start) or a Procfile web line"
	case "express", "hono", "fastify", "nestjs", "node":
		return "add scripts.start to package.json or set the start command in gregale.yaml (hosting.start)"
	case "go-net-http", "gin":
		return "set the start command in gregale.yaml (hosting.start) or a Procfile web line"
	}
	return ""
}

var serverFrameworkLabels = map[string]string{
	"fastapi": "FastAPI", "django": "Django", "flask": "Flask",
	"express": "Express", "hono": "Hono", "fastify": "Fastify", "nestjs": "NestJS", "node": "Node",
	"go-net-http": "Go net/http", "gin": "Gin",
}

// DisplayName is the human name of a server framework, or "App" for any
// other value, so CLI and agent output never echoes an unknown identifier.
func DisplayName(framework string) string {
	if label, ok := serverFrameworkLabels[framework]; ok {
		return label
	}
	return "App"
}
