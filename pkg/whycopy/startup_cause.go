package whycopy

import (
	"fmt"
	"path"
	"regexp"
	"slices"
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
	// App is the app whose environment to change, when it is not the failed
	// app itself: a pull-request preview takes its values from the
	// production app.
	App string
	// Scope is the environment to change; empty is the default one.
	Scope string
	// Preview marks a pull request's deployment, which reads its values from
	// the production app's pr-preview scope and never from production.
	Preview bool
	// Refs maps a variable to the secret it reads, where the deployment's
	// env_secrets or its environment names one.
	Refs map[string]string
	// ListedOnly marks a deployment with env_secrets: it receives no secret
	// outside Refs, so setting an unlisted one changes nothing.
	ListedOnly bool
	// Suppressed are the names Environment keeps from the app.
	Suppressed  []string
	Environment string
}

// The cause patterns below match one output line. What they capture reaches
// error_why and error_fix, which are mailed and sent to webhooks, so each
// captures a name or a path and never a value or a whole line.
var (
	// envName needs an underscore: "JSON is required" and "URL not found"
	// are about data, not configuration.
	envName = `['"\x60$]?\$?\{?([A-Z][A-Z0-9]*(?:_[A-Z0-9]+)+)\}?['"\x60]?`

	// "Set the DATABASE_URL environment variable", as an instruction: at the
	// start of a sentence, so "Successfully set NODE_ENV" is not one.
	setInstruction = regexp.MustCompile(`(?:^|[.:;!?] |\b[Pp]lease )(?i:set|define|provide) (?:the )?` + envName)

	missingEnvPatterns = []*regexp.Regexp{
		// "SUPABASE_URL is required in production", "DATABASE_URL is not set",
		// "SECRET_KEY environment variable must be set".
		regexp.MustCompile(envName + `:? (?:(?:environment|env) (?:variable|var) )?(?:must be (?:set|defined|configured|provided|specified)\b|(?:(?:is|was|are|has) )?(?:not (?:been )?(?:set|defined|configured|provided|specified)\b|required\b|missing\b|undefined\b|unset\b))`),
		// "Missing required environment variable: DATABASE_URL".
		regexp.MustCompile(`\b(?i:missing|required|undefined|unset)(?: (?i:the|required|env|environment|variable|variables|var|vars|secret|setting))*:? ` + envName),
		setInstruction,
		// "Production requires AUTH_PUBLIC_BASE_URL to be the public origin".
		regexp.MustCompile(`\b(?:requires|must set|must define|needs) ` + envName),
		// A shell's ${UUID:?} and `set -u`.
		regexp.MustCompile(`: ([A-Z][A-Z0-9_]{2,}): (?:parameter (?:null or )?not set|unbound variable|[A-Z0-9_]+ (?:is )?not set)`),
	}
	// decouple's own message, which names a default the app does not have.
	decouplePattern = regexp.MustCompile(`\b([A-Z][A-Z0-9_]*) not found\. Declare it as envvar`)

	// Python os.environ["DATABASE_URL"]. A dict or a DataFrame column raises
	// the same line, so the traceback above it has to show os.environ.
	keyErrorPattern = regexp.MustCompile(`^KeyError: '([A-Z][A-Z0-9_]*)'$`)
	environRead     = regexp.MustCompile(`\benviron\b|File "(?:<frozen os>|[^"]*/os\.py)"`)

	// A line that reports a variable and carries on is not the cause:
	// "WEBAPP_URL not set: opening a free https tunnel...".
	carriedOn = regexp.MustCompile(`(?i)\b(?:warn|warning|default|defaults|defaulting|optional|skipping|disabled|disabling|fallback|falling back|using|opening|ignoring|continuing)\b`)

	// A line that reports a variable is there: "NODE_ENV is set to
	// production", "DATABASE_URL: set".
	alreadySet = regexp.MustCompile(`(?i)\b(?:successfully|loaded|found)\b|\b(?:is|was|are) (?:already |now )?set\b|: (?:set|ok|present|yes)(?:[,;.)]|\s*$)`)
	notFound   = regexp.MustCompile(`(?i)\bnot found\b`)
	assignment = regexp.MustCompile(`\b([A-Z][A-Z0-9_]*)=\S`)

	// "Set NODE_ENV to production" reports a value or asks for one; only
	// "Set DATABASE_URL to your connection string" is surely an instruction.
	setToValue = regexp.MustCompile(`^ to `)
	setToYours = regexp.MustCompile(`^ to (?:your|an?|the|point)\b`)

	// An undeclared identifier or a refused row names code or data, though
	// its wording is a missing variable's: "API_URL is not defined".
	codeOrData = regexp.MustCompile(`\b(?:ReferenceError|NameError|UnboundLocalError|AttributeError|\w*Violation|IntegrityError|ProgrammingError|OperationalError|DataError|HTTPError)\b|\bpsycopg\d?\.|\bsqlalchemy\.exc\.|(?i:\bnull value\b|\b(?:in|from) (?:the )?(?:response|request|body|payload|column|row|record|header)s?\b|\b(?:http|status)(?: code)?:? ?[45]\d\d\b)`)

	// errorMarked is a line its writer called an error, and trailer one that
	// follows the last message: a stack frame or the runtime's sign-off.
	errorMarked = regexp.MustCompile(`(?i:error|exception|fatal|panic|critical|emerg)(?: \[[A-Z_]+\])?(?:[\]:"]| - )|\b(?:ERROR|FATAL|CRITICAL)\b`)
	trailer     = regexp.MustCompile(`^(?:at |\.\.\. |goroutine |File "|note: |exit status |Node\.js v|[}^\]]+$)`)

	// signOff is what a server or package manager says after the error that
	// stopped it.
	signOff = regexp.MustCompile(`(?i)^npm (?:err!|error|notice)|\b(?:application startup failed|worker failed to boot|worker \(pid:?\s*\d+\)|shutting down|exiting\b|exited with code)`)

	// These errors are as often about a request or a row as about the
	// environment, so the name or the line has to say it is configuration.
	generalError  = regexp.MustCompile(`\b(?:ValueError|TypeError|RangeError|AssertionError|ValidationError|KeyError)\b`)
	configMention = regexp.MustCompile(`(?i)\b(?:env|environment|variables?|config\w*|settings?)\b`)
	configName    = regexp.MustCompile(`_(?:URL|URI|DSN|KEY|SECRET|TOKEN|PASSWORD|HOST|PORT|DATABASE|ENV|DIR|PATH|BUCKET|REGION|ENDPOINT|DOMAIN|ORIGIN)$`)

	// quotedOrPath is the part of a line that names a thing: a file called
	// default.conf does not mean the app carried on with a default.
	quotedOrPath = regexp.MustCompile(`'[^']*'|"[^"]*"|\S*/\S*`)

	// A client given no address at all: the variable was read without a
	// check, so the output has no name to give.
	unsetURLPattern = regexp.MustCompile(`Expected string or URL object, got None|supabase(?:Url|Key) is required`)

	permissionPatterns = []*regexp.Regexp{
		regexp.MustCompile(`Permission denied: '(/[^'\n]{1,200})'`),                                        // Python
		regexp.MustCompile(`EACCES: permission denied, \w+ '(/[^'\n]{1,200})'`),                            // Node
		regexp.MustCompile(`mkdir\(\) "(/[^"\n]{1,200})" failed \(13: Permission denied\)`),                // nginx
		regexp.MustCompile(`(?:create|open|touch)(?: directory)? '?([^\s':]{1,200})'?: Permission denied`), // sh
	}
	notExecutablePattern = regexp.MustCompile(`guest-init: [^\n]*fork/exec (/\S{1,200}): permission denied`)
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
	// Python prints a library's own exception with its module
	// ("psycopg2.errors.UndefinedTable: ..."), whatever the class is called.
	raisedError = regexp.MustCompile(`^(?:Uncaught )?[\w.]*(?:Error|Exception)(?: \[[A-Z_]+\])?: |^(?:[A-Za-z_]\w*\.)+[A-Z]\w*(?:: |$)|^(?:panic|fatal error): |^thread '[^']*' (?:\(\d+\) )?panicked at|^Traceback \(most recent call last\)`)
)

// StartupCrashCause returns the why and fix for a startup crash whose output
// names its cause, or empty strings when it does not. It reads the output
// from the end, where the error that stopped the process is.
func StartupCrashCause(c StartupCrash) (why, fix string) {
	// Only guest-init's own line is about the start command; the app may log a
	// helper it could not run and carry on.
	// A refused system binary (/bin/busybox) is not a missing mode bit in the
	// customer's own files, and its cause is not known here.
	if m := notExecutablePattern.FindStringSubmatch(c.Output); m != nil && !systemBinary.MatchString(m[1]) {
		return fmt.Sprintf("the start command %s is not marked executable, so it could not run", copyValue(m[1])),
			fmt.Sprintf("• in a Dockerfile, run `RUN chmod +x %s` as root after copying it, or start it through a shell: `CMD [\"sh\", \"%s\"]`\n• or commit the mode: `git update-index --chmod=+x %s`, then deploy again",
				commandPath(m[1]), commandPath(m[1]), path.Base(commandPath(m[1])))
	}
	lines := strings.Split(c.Output, "\n")
	last := true // no message below this line
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		// The first line of a detail carries vmmd's prefix before the output.
		if _, output, ok := strings.Cut(line, "exited before becoming ready): "); ok {
			line = strings.TrimSpace(output)
		}
		if line == "" || strings.HasPrefix(line, "guest-init: ") {
			continue
		}
		marked := errorMarked.MatchString(line)
		if (last || marked) && (decouplePattern.MatchString(line) || !carriedOn.MatchString(quotedOrPath.ReplaceAllString(line, ""))) {
			if why, fix := startupLineCause(line, c); why != "" {
				return why, fix
			}
		}
		if m := keyErrorPattern.FindStringSubmatch(line); m != nil && readFromEnviron(lines[:i]) {
			return missingEnvCause(shortPartName(m[1]), c)
		}
		if signOff.MatchString(line) || trailer.MatchString(line) {
			continue
		}
		if marked || raisedError.MatchString(line) {
			break
		}
		last = false
	}
	if strings.Contains(c.Output, api.StartupCleanExitMarker) {
		return "your start command finished with exit status 0 instead of staying up to serve requests; nothing crashed, it ran to completion",
			"• make the start command run your server in the foreground, listening on $PORT; a script that only defines or builds the app, or starts it in the background, ends at once\n• a Flask or FastAPI app needs a server package: add gunicorn (Flask) or uvicorn (FastAPI) to requirements.txt\n• a bot or queue consumer that serves no HTTP is a worker: set `execution_mode: worker` in gregale.yaml (Hobby plan and up)\n• read what it printed: `gregale logs <slug> --since 30m`"
	}
	return "", ""
}

// startupLineCause explains line. Apps log what they do without and carry on,
// so the caller passes only a line that is marked as an error or is the last
// thing the app said.
func startupLineCause(line string, c StartupCrash) (why, fix string) {
	if schemaDeniedPattern.MatchString(line) {
		return "PostgreSQL refused a schema change: the serving DATABASE_URL cannot create or alter tables",
			"• attach the database for migrations: `gregale postgres attach <db> <slug> --env MIGRATION_DATABASE_URL --access migration`\n• run the change in release.command (gregale.yaml), which receives that credential, then deploy again"
	}
	if unsetURLPattern.MatchString(line) {
		return "your app opened a database or API client with no address: the environment variable it reads the URL or key from is not set here",
			"• find the variable your code passes to that client, and set it: " + c.setEnvCommand("<NAME>") + "\n• see which names are set: " + c.listEnvCommand() + "\n• deploy again"
	}
	if name := missingEnvName(line); name != "" {
		return missingEnvCause(name, c)
	}
	for _, pattern := range permissionPatterns {
		if m := pattern.FindStringSubmatch(line); m != nil {
			return fmt.Sprintf("your app was refused access to %s: without a USER in the Dockerfile it runs as uid 1000, not root", copyValue(m[1])),
				"• if your app reads or runs that file, give uid 1000 access in the Dockerfile, such as `COPY --chown=1000:1000`\n• if your app writes there, use /tmp for scratch files (lost when the app parks), or create the directory in the Dockerfile and `chown` it to uid 1000\n• or add `USER root` to the Dockerfile\n• keep data that must last in managed PostgreSQL or a bucket (`gregale add bucket <name> --app <slug>`)"
		}
	}
	if m := pythonModulePattern.FindStringSubmatch(line); m != nil {
		return fmt.Sprintf("Python could not import %q: it is neither installed nor on the import path", m[1]),
			"• if it is a dependency, add its package to requirements.txt or pyproject.toml\n• if it is your own code, check that the file is committed (with the same upper and lower case) and that the start command runs from the folder that contains it\n• deploy again"
	}
	if m := nodeModulePattern.FindStringSubmatch(line); m != nil && ownFile(m[1]) {
		return fmt.Sprintf("Node could not load %q, a file of your app", copyValue(m[1])),
			"• if a build step produces it, check that the build runs and writes it there (such as `tsc` for dist/)\n• otherwise check that the file is committed, with the same upper and lower case\n• check that the start command points at it, then deploy again"
	}
	if m := nodeModulePattern.FindStringSubmatch(line); m != nil {
		return fmt.Sprintf("Node could not load %q", copyValue(m[1])),
			"• if it is missing from package.json, add it there (not only to devDependencies)\n• if it is listed, the app layer may have left it out: Gregale ships only the node_modules files your start and release commands load, and a module loaded by a name built at runtime can be missed; set `trace_dependencies: false` in gregale.yaml to ship all of node_modules\n• deploy again"
	}
	return "", ""
}

// missingEnvCause explains a crash on the unset variable name.
func missingEnvCause(name string, c StartupCrash) (why, fix string) {
	secret, mapped := c.Refs[name]
	if !mapped && slices.Contains(c.Suppressed, name) {
		return fmt.Sprintf("your app stopped because it requires %s, and its %s environment is set to keep that name from the app", name, c.Environment),
			fmt.Sprintf("• let it through, then deploy again: `gregale env ref set %s --environment %s %s=%s%s`\n• if the app has no secret by that name yet, set it first: %s", c.appFlag(), c.Environment, name, api.SecretRefPrefix, name, c.setEnvCommand(name))
	}
	if !mapped && c.ListedOnly {
		return fmt.Sprintf("your app stopped because it requires %s, and this deployment's env_secrets does not list it: a deployment with env_secrets receives only the secrets it lists", name),
			fmt.Sprintf("• add `%s: %s%s` to env_secrets, then deploy again\n• if the app has no secret by that name yet, set it first: %s", name, api.SecretRefPrefix, name, c.setEnvCommand(name))
	}
	if secret == "" {
		secret = name
	}
	where := "on this app"
	if c.Preview {
		where = "for previews, which never get production's values"
	} else if c.Scope != "" && c.Scope != api.DefaultEnvScope {
		where = "in its " + c.Scope + " environment"
	}
	if secret != name {
		where += fmt.Sprintf(" (it is read from the secret %s)", secret)
	}
	return fmt.Sprintf("your app stopped because it requires %s, and no usable value is set %s", name, where),
		fmt.Sprintf("• set it, then deploy again: %s\n• startup stops at the first missing name, so check the others your app requires too: %s", c.setEnvCommand(secret), c.listEnvCommand())
}

// readFromEnviron reports whether the traceback that ends after lines read
// os.environ.
func readFromEnviron(lines []string) bool {
	for i := len(lines) - 1; i >= 0; i-- {
		if environRead.MatchString(lines[i]) {
			return true
		}
		if strings.Contains(lines[i], "Traceback (most recent call last)") {
			return false
		}
	}
	return false
}

// missingEnvName returns the variable line says is not set, or "".
func missingEnvName(line string) string {
	if m := decouplePattern.FindStringSubmatch(line); m != nil {
		return shortPartName(m[1])
	}
	if codeOrData.MatchString(line) || carriedOn.MatchString(line) || alreadySet.MatchString(notFound.ReplaceAllString(line, "")) {
		return ""
	}
	for _, pattern := range missingEnvPatterns {
		m := pattern.FindStringSubmatchIndex(line)
		if m == nil {
			continue
		}
		name := line[m[2]:m[3]]
		if strings.HasPrefix(name, "ERR_") || strings.HasPrefix(line[m[1]:], "=") || assignsAnother(line, name) ||
			(pattern == setInstruction && setToValue.MatchString(line[m[1]:]) && !setToYours.MatchString(line[m[1]:])) {
			continue
		}
		if generalError.MatchString(line) && !configMention.MatchString(line) && !configName.MatchString(name) {
			continue
		}
		return shortPartName(name)
	}
	return ""
}

// assignsAnother reports whether line gives a value to a variable other than
// name: a line that lists settings is not the one that stopped the app. An
// example value for name itself is part of an instruction.
func assignsAnother(line, name string) bool {
	for _, m := range assignment.FindAllStringSubmatch(line, -1) {
		if m[1] != name {
			return true
		}
	}
	return false
}

func (c StartupCrash) setEnvCommand(name string) string {
	return fmt.Sprintf("`gregale env set %s %s=<value>`", c.envTarget(), name)
}

func (c StartupCrash) listEnvCommand() string {
	return fmt.Sprintf("`gregale env list %s`", c.envTarget())
}

// envTarget is the flags that name the environment the failed deployment
// reads. A value set in another one leaves the next deploy failing the same.
func (c StartupCrash) envTarget() string {
	target := c.appFlag()
	if c.Scope != "" && c.Scope != api.DefaultEnvScope {
		target += " --env " + c.Scope
	}
	return target
}

func (c StartupCrash) appFlag() string {
	if c.App != "" {
		return "--app " + c.App
	}
	return "--app <slug>"
}

// ownFile reports whether a module Node could not load is a file of the app,
// by path, and not a dependency.
func ownFile(module string) bool {
	return (strings.HasPrefix(module, ".") || strings.HasPrefix(module, "/")) && !strings.Contains(module, "node_modules/")
}

// commandPath is a captured path for use in a command, which a shortened one
// would break.
func commandPath(value string) string {
	return strings.ReplaceAll(value, "`", "'")
}

// copyValue makes a captured path safe inside copy: short, and without the
// backticks that mark runnable commands.
func copyValue(value string) string {
	return strings.ReplaceAll(shortPartName(value), "`", "'")
}
