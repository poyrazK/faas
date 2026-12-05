package frameworkprofile

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// stateDirectoryInstructions are the Dockerfile instructions that create,
// enter or point an app at a directory.
var stateDirectoryInstructions = map[string]bool{
	"RUN": true, "WORKDIR": true, "ENV": true, "COPY": true, "ADD": true,
}

// absolutePathToken finds absolute paths in an instruction: a "/" at the start
// or after whitespace, "=", a quote, a bracket or a comma, so the "/data" in
// https://example.com/data or a relative app/data is not one.
var absolutePathToken = regexp.MustCompile(`(?:^|[\s="'\[,])(/[^\s"'\],;&|)]*)`)

// stateDirectoryWarning reports a Dockerfile whose final stage uses a
// directory where guest-init's runtime check records writes as high severity
// (/data, /db and the PostgreSQL and MySQL data directories). The deploy
// scan refuses a VOLUME there but let `RUN mkdir /data` through with no
// warning, so the first sign was files missing after a park (production test
// 2026-12-04).
func stateDirectoryWarning(dockerfile string) (Warning, bool) {
	dir := ""
	for _, line := range finalStageInstructions(dockerfile) {
		fields := strings.Fields(line)
		if len(fields) < 2 || !stateDirectoryInstructions[strings.ToUpper(fields[0])] {
			continue
		}
		for _, m := range absolutePathToken.FindAllStringSubmatch(line[len(fields[0]):], -1) {
			if p := path.Clean(m[1]); api.StatelessAdvisoryPathSeverity(p) == api.StatelessAdvisorySeverityHigh {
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
