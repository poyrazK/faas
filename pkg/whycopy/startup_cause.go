package whycopy

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// StartupCrash is the observed value for a CodeAppStartupCrash. The catalog
// copy said only that the process exited, so the cause stayed in the last
// line of a traceback: in the three weeks to 2026-12-22 most customer deploy
// failures on production were an app stopping on an unset variable, one app
// about 300 times in a row, and the stored why and fix never named it.
type StartupCrash struct {
	// Output is the failure detail with the workload's last output lines.
	Output string
	// PreviewParent is the production app's slug when the failed app is a
	// pull-request preview: previews take their values from its pr-preview
	// scope and never from production.
	PreviewParent string
}

// The cause patterns below match one output line. What they capture reaches
// error_why and error_fix, which are mailed and sent to webhooks, so each
// captures a name or a path and never a value or a whole line.
var (
	// envName needs an underscore: "JSON is required" and "URL not found"
	// are about data, not configuration.
	envName = `['"\x60$]?\$?\{?([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)\}?['"\x60]?`

	missingEnvPatterns = []*regexp.Regexp{
		// "SUPABASE_URL is required in production", "DATABASE_URL is not set",
		// "SECRET_KEY environment variable must be set",
		// "DEBUG_MODE not found. Declare it as envvar" (decouple).
		regexp.MustCompile(envName + `:? (?:(?:environment|env) (?:variable|var) )?(?:(?:is|was|are|must be|has) )?(?:not (?:been )?(?:set|defined|configured|provided|specified)\b|required\b|missing\b|undefined\b|unset\b|set\b|defined\b|provided\b|not found\. Declare it as envvar)`),
		// "Missing required environment variable: DATABASE_URL",
		// "Set the DATABASE_URL environment variable".
		regexp.MustCompile(`(?i:missing|required|undefined|unset|set|define|provide)(?: (?i:the|required|env|environment|variable|variables|var|vars|secret|setting))*:? ` + envName),
		// "Production requires AUTH_PUBLIC_BASE_URL to be the public origin".
		regexp.MustCompile(`\b(?:requires|must set|must define|needs) ` + envName),
		// Python os.environ["DATABASE_URL"].
		regexp.MustCompile(`^KeyError: '([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)'$`),
		// A shell's ${UUID:?} and `set -u`.
		regexp.MustCompile(`: ([A-Z][A-Z0-9_]{2,}): (?:parameter (?:null or )?not set|unbound variable|[A-Z0-9_]+ (?:is )?not set)`),
	}
	// A line that reports a variable and carries on is not the cause:
	// "WEBAPP_URL not set: opening a free https tunnel...".
	carriedOn = regexp.MustCompile(`(?i)\b(?:warn|warning|default|defaults|defaulting|optional|skipping|disabled|disabling|fallback|falling back|using|opening|ignoring|continuing)\b`)

	// A client given no address at all: the variable was read without a
	// check, so the output has no name to give.
	unsetURLPattern = regexp.MustCompile(`Expected string or URL object, got None|supabase(?:Url|Key) is required`)

	permissionPatterns = []*regexp.Regexp{
		regexp.MustCompile(`Permission denied: '(/[^'\n]{1,200})'`),                                        // Python
		regexp.MustCompile(`EACCES: permission denied, \w+ '(/[^'\n]{1,200})'`),                            // Node
		regexp.MustCompile(`mkdir\(\) "(/[^"\n]{1,200})" failed \(13: Permission denied\)`),                // nginx
		regexp.MustCompile(`(?:create|open|touch)(?: directory)? '?([^\s':]{1,200})'?: Permission denied`), // sh
	}
	notExecutablePattern = regexp.MustCompile(`fork/exec (/\S{1,200}): permission denied`)
	systemBinary         = regexp.MustCompile(`^/(?:usr/)?s?bin/`)

	pythonModulePattern = regexp.MustCompile(`ModuleNotFoundError: No module named '([A-Za-z0-9_.]{1,100})'`)

	// NodeModuleMissing matches Node's error for a module it cannot find,
	// from require (`Cannot find module 'x'`) or import (`Cannot find
	// package 'x'`, `Cannot find module '/app/node_modules/x/y.mjs'`).
	nodeModulePattern = regexp.MustCompile(`Cannot find (?:module|package) '([^'\n]{1,200})'`)

	// PostgreSQL's wording for a refused schema change: creating in a
	// schema, or altering an object the role does not own. A bare 42501 also
	// covers "permission denied for table", a missing DML grant that a
	// migration credential does not fix.
	schemaDeniedPattern = regexp.MustCompile(`(?i)permission denied for schema \S+|must be owner of (?:table|schema|sequence|view|materialized view|index|type|function) \S+`)

	// raisedError is a line that states why the process stopped. The search
	// ends there: an earlier line is about something the app survived.
	raisedError = regexp.MustCompile(`^(?:Uncaught )?[\w.]*(?:Error|Exception)(?: \[[A-Z_]+\])?: `)
)

// StartupCrashCause returns the why and fix for a startup crash whose output
// names its cause, or empty strings when it does not. It reads the output
// from the end, where the error that stopped the process is.
func StartupCrashCause(c StartupCrash) (why, fix string) {
	// A refused system binary (/bin/busybox) is not a missing mode bit in the
	// customer's own files, and its cause is not known here.
	if m := notExecutablePattern.FindStringSubmatch(c.Output); m != nil && !systemBinary.MatchString(m[1]) {
		return fmt.Sprintf("the start command %s is not marked executable, so it could not run", copyValue(m[1])),
			fmt.Sprintf("• in a Dockerfile, run `RUN chmod +x %s` as root after copying it, or start it through a shell: `CMD [\"sh\", \"%s\"]`\n• or commit the mode: `git update-index --chmod=+x %s`, then deploy again",
				copyValue(m[1]), copyValue(m[1]), path.Base(copyValue(m[1])))
	}
	lines := strings.Split(c.Output, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		// The first line of a detail carries vmmd's prefix before the output.
		if _, output, ok := strings.Cut(line, "exited before becoming ready): "); ok {
			line = strings.TrimSpace(output)
		}
		if line == "" || strings.HasPrefix(line, "guest-init: ") {
			continue
		}
		if why, fix := startupLineCause(line, c.PreviewParent); why != "" {
			return why, fix
		}
		if raisedError.MatchString(line) {
			break
		}
	}
	if strings.Contains(c.Output, api.StartupCleanExitMarker) {
		return "your start command finished with exit status 0 instead of staying up to serve requests; nothing crashed, it ran to completion",
			"• make the start command run your server in the foreground, listening on $PORT; a script that only defines or builds the app, or starts it in the background, ends at once\n• a bot or queue consumer that serves no HTTP is a worker: set `execution_mode: worker` in gregale.yaml (Hobby plan and up)\n• read what it printed: `gregale logs <slug> --since 30m`"
	}
	return "", ""
}

func startupLineCause(line, previewParent string) (why, fix string) {
	if schemaDeniedPattern.MatchString(line) {
		return "PostgreSQL refused a schema change: the serving DATABASE_URL cannot create or alter tables",
			"• attach the database for migrations: `gregale postgres attach <db> <slug> --env MIGRATION_DATABASE_URL --access migration`\n• run the change in release.command (gregale.yaml), which receives that credential, then deploy again"
	}
	if unsetURLPattern.MatchString(line) {
		return "your app opened a database or API client with no address: the environment variable it reads the URL or key from is not set here",
			"• find the variable your code passes to that client, and set it: " + setEnvCommand("<NAME>", previewParent) + "\n• see which names are set: " + listEnvCommand(previewParent) + "\n• deploy again"
	}
	if name := missingEnvName(line); name != "" {
		where := "on this app"
		if previewParent != "" {
			where = "for previews, which never get production's values"
		}
		return fmt.Sprintf("your app stopped because it requires %s, and no usable value is set %s", name, where),
			fmt.Sprintf("• set it, then deploy again: %s\n• startup stops at the first missing name, so check the others your app requires too: %s", setEnvCommand(name, previewParent), listEnvCommand(previewParent))
	}
	for _, pattern := range permissionPatterns {
		if m := pattern.FindStringSubmatch(line); m != nil {
			return fmt.Sprintf("your app tried to write to %s and was refused: without a USER in the Dockerfile it runs as uid 1000, not root", copyValue(m[1])),
				"• write scratch files under /tmp, which every app can write to and which is lost when the app parks\n• in a Dockerfile, create the directory and `chown` it to uid 1000, or add `USER root`\n• keep data that must last in managed PostgreSQL or a bucket (`gregale add bucket <name> --app <slug>`)"
		}
	}
	if m := pythonModulePattern.FindStringSubmatch(line); m != nil {
		return fmt.Sprintf("Python could not import %q: it is neither installed nor on the import path", m[1]),
			"• if it is a dependency, add its package to requirements.txt or pyproject.toml\n• if it is your own code, check that the file is committed (with the same upper and lower case) and that the start command runs from the folder that contains it\n• deploy again"
	}
	if m := nodeModulePattern.FindStringSubmatch(line); m != nil {
		return fmt.Sprintf("Node could not load %q", copyValue(m[1])),
			"• if it is missing from package.json, add it there (not only to devDependencies)\n• if it is listed, the app layer may have left it out: Gregale ships only the node_modules files your start and release commands load, and a module loaded by a name built at runtime can be missed; set `trace_dependencies: false` in gregale.yaml to ship all of node_modules\n• deploy again"
	}
	return "", ""
}

// missingEnvName returns the variable line says is not set, or "".
func missingEnvName(line string) string {
	if carriedOn.MatchString(line) {
		return ""
	}
	for _, pattern := range missingEnvPatterns {
		if m := pattern.FindStringSubmatch(line); m != nil && !strings.HasPrefix(m[1], "ERR_") {
			return shortPartName(m[1])
		}
	}
	return ""
}

func setEnvCommand(name, previewParent string) string {
	if previewParent != "" {
		return fmt.Sprintf("`gregale env set --app %s --env pr-preview %s=<value>`", previewParent, name)
	}
	return fmt.Sprintf("`gregale env set --app <slug> %s=<value>`", name)
}

func listEnvCommand(previewParent string) string {
	if previewParent != "" {
		return fmt.Sprintf("`gregale env list --app %s --env pr-preview`", previewParent)
	}
	return "`gregale env list --app <slug>`"
}

// copyValue makes a captured path safe inside copy: short, and without the
// backticks that mark runnable commands.
func copyValue(value string) string {
	return strings.ReplaceAll(shortPartName(value), "`", "'")
}
