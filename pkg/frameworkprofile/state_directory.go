package frameworkprofile

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// absolutePathToken finds absolute paths in an instruction: a "/" at the start
// or after whitespace, "=", a quote, a bracket or a comma, so the "/data" in
// https://example.com/data or a relative app/data is not one.
var absolutePathToken = regexp.MustCompile(`(?:^|[\s="'\[,])(/[^\s"'\],;&|)]*)`)

// runCommandSeparator splits a RUN instruction into the commands it chains.
var runCommandSeparator = regexp.MustCompile(`&&|\|\||[;|]`)

// runNonWritingCommands remove or test a path; naming /data does not mean
// the image keeps or the app writes it (`RUN rm -rf /data`,
// `[ -d /data ] || …`).
var runNonWritingCommands = map[string]bool{
	"rm": true, "rmdir": true, "unlink": true, "test": true, "[": true, "[[": true,
}

// runCommandPrefixes come before the command itself in a chained RUN.
var runCommandPrefixes = map[string]bool{
	"sudo": true, "exec": true, "env": true, "command": true, "nohup": true,
	"then": true, "do": true, "else": true, "!": true,
}

// shellAssignment is a `NAME=value` word ahead of a command.
var shellAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// stateDirectoryWarning reports a Dockerfile whose final stage creates, enters
// or points the app at a directory where guest-init's runtime check records
// writes as high severity (/data, /db and the PostgreSQL and MySQL data
// directories). The deploy scan refuses a VOLUME there but let
// `RUN mkdir /data` through with no warning, so the first sign was files
// missing after a park (production test 2026-12-04).
func stateDirectoryWarning(dockerfile string) (Warning, bool) {
	dir := ""
	for _, line := range finalStageInstructions(dockerfile) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		args := strings.TrimSpace(line[len(fields[0]):])
		for _, p := range instructionStatePaths(strings.ToUpper(fields[0]), args) {
			if api.StatelessAdvisoryPathSeverity(p) == api.StatelessAdvisorySeverityHigh {
				dir = p
				break
			}
		}
		if dir != "" {
			break
		}
	}
	if dir == "" {
		return Warning{}, false
	}
	return Warning{Code: "local_state_directory", Sources: []string{"Dockerfile"}, Message: fmt.Sprintf(
		"the Dockerfile uses %s. Gregale apps keep no data on local disk: files the app writes there are lost when it parks or redeploys. "+
			"Keep records in managed PostgreSQL (`gregale add postgres --app <app>`, Hobby plan and up) and files in object storage (`gregale add bucket <name> --app <app>`).",
		dir)}, true
}

// instructionStatePaths returns the absolute paths an instruction leaves in
// the image or points the app at: WORKDIR's directory, ENV values, a COPY or
// ADD destination (not its sources, which may be another stage's), and the
// arguments of RUN commands other than removals and tests.
func instructionStatePaths(instruction, args string) []string {
	switch instruction {
	case "WORKDIR", "ENV":
		return absolutePaths(args)
	case "COPY", "ADD":
		return absolutePaths(copyDestination(args))
	case "RUN":
		var out []string
		for _, command := range runCommandSeparator.Split(execFormCommand(args), -1) {
			if !runNonWritingCommands[runCommandName(command)] {
				out = append(out, absolutePaths(command)...)
			}
		}
		return out
	}
	return nil
}

func absolutePaths(s string) []string {
	var out []string
	for _, m := range absolutePathToken.FindAllStringSubmatch(s, -1) {
		out = append(out, path.Clean(m[1]))
	}
	return out
}

// execFormCommand turns an exec-form argument list (`["rm", "-rf", "/data"]`)
// into one command line; shell form comes back as it is.
func execFormCommand(args string) string {
	var argv []string
	if strings.HasPrefix(args, "[") && json.Unmarshal([]byte(args), &argv) == nil {
		return strings.Join(argv, " ")
	}
	return args
}

// copyDestination is a COPY or ADD instruction's last argument, after its
// --from, --chown and other flags.
func copyDestination(args string) string {
	var argv []string
	if strings.HasPrefix(args, "[") && json.Unmarshal([]byte(args), &argv) == nil {
		if len(argv) == 0 {
			return ""
		}
		return argv[len(argv)-1]
	}
	var operands []string
	for _, field := range strings.Fields(args) {
		if !strings.HasPrefix(field, "--") {
			operands = append(operands, field)
		}
	}
	if len(operands) < 2 {
		return ""
	}
	return operands[len(operands)-1]
}

// runCommandName is the program a chained RUN command starts, without its
// directory (`/bin/rm` is rm), past variable assignments, sudo and the like.
func runCommandName(command string) string {
	for _, word := range strings.Fields(command) {
		word = strings.TrimLeft(word, "({")
		if word == "" || runCommandPrefixes[word] || shellAssignment.MatchString(word) {
			continue
		}
		return path.Base(word)
	}
	return ""
}

// finalStageInstructions returns the instructions after the Dockerfile's last
// FROM, one per element, with line continuations joined and comments dropped.
// An earlier build stage's directories do not reach the image that runs.
func finalStageInstructions(dockerfile string) []string {
	var out []string
	var current strings.Builder
	flush := func() {
		if s := strings.TrimSpace(current.String()); s != "" {
			out = append(out, s)
		}
		current.Reset()
	}
	for _, raw := range strings.Split(strings.ReplaceAll(dockerfile, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasSuffix(line, "\\") {
			current.WriteString(strings.TrimSuffix(line, "\\"))
			current.WriteByte(' ')
			continue
		}
		current.WriteString(line)
		flush()
	}
	flush()
	for i := len(out) - 1; i >= 0; i-- {
		if fields := strings.Fields(out[i]); len(fields) > 0 && strings.EqualFold(fields[0], "FROM") {
			return out[i+1:]
		}
	}
	return out
}
