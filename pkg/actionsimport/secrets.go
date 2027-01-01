package actionsimport

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// secretPrefix keeps a secret named PATH from replacing the shell's variable,
// and one named like a variable of the workflow from replacing that. SECRET_
// alone would not do: workflows have variables such as SECRET_KEY.
const secretPrefix = "JOB_SECRET_"

var (
	secretName      = regexp.MustCompile(`secrets(?:\.|\[')([A-Za-z0-9_]+)|github\.token`)
	secretReference = regexp.MustCompile(`^secrets(?:\.[A-Za-z0-9_]+|\['[A-Za-z0-9_]+'\])$`)
)

// readSecrets collects the names of the workflow's secrets. GitHub ignores
// their case.
func (c *converter) readSecrets(raw []byte, from string) error {
	if from == "" {
		return nil
	}
	if _, prob := api.ParseSandboxJobSecretPath(from + "/KEY"); prob != nil {
		return fmt.Errorf("give the secrets' place as PROJECT/ENVIRONMENT, with an environment other than production")
	}
	c.secretsFrom, c.secrets = from, map[string]bool{}
	for _, m := range secretName.FindAllSubmatch(raw, -1) {
		if len(m[1]) > 0 {
			c.secrets[strings.ToUpper(string(m[1]))] = true
		}
	}
	return nil
}

// secret returns the variable that holds the secret an expression names.
func (c *converter) secret(expr, name string) (string, error) {
	name = strings.ToUpper(name)
	if name == "" {
		name = "GITHUB_TOKEN"
	}
	switch {
	case c.secretsFrom == "":
		return "", fmt.Errorf("it needs the secret %s. To keep the step, import the job with --secrets", name)
	case name == "GITHUB_TOKEN":
		return "", fmt.Errorf("it needs GITHUB_TOKEN, which GitHub gives only to its own runners. Store a token of your own as a secret with another name, and use that")
	case !secretReference.MatchString(expr):
		return "", fmt.Errorf("it uses the expression ${{ %s }}, and only a secret's plain name is converted", expr)
	case api.ValidateSecretKey(name) != nil || api.ValidateSecretKey(secretPrefix+name) != nil:
		return "", fmt.Errorf("it needs the secret %s, whose name is not valid for a sandbox job secret", name)
	}
	return secretPrefix + name, nil
}

// addSecrets gives the job the secrets that its converted steps use.
func (c *converter) addSecrets() error {
	var used []string
	for _, name := range slices.Sorted(maps.Keys(c.secrets)) {
		variable := secretPrefix + name
		if !slices.ContainsFunc(c.Spec.Steps, func(s api.SandboxJobStep) bool {
			return strings.Contains(s.Command[len(s.Command)-1], "${"+variable+"}")
		}) {
			continue
		}
		used = append(used, name)
		c.Spec.Secrets = append(c.Spec.Secrets, api.SandboxJobSecretRef{Env: variable, Reference: c.secretsFrom + "/" + name})
	}
	if len(used) == 0 {
		return nil
	}
	if len(used) > api.SandboxJobSecretMaxBindings {
		return fmt.Errorf("job %s uses %d secrets, and a sandbox job holds %d. Split the job, or take the secrets it does not need out of the env of the workflow and the job, and import it again: %s", c.Job, len(used), api.SandboxJobSecretMaxBindings, strings.Join(used, ", "))
	}
	c.note("Every step can read the job's secrets, also a step that does not name them: %s", strings.Join(used, ", "))
	c.note("The job does not start until each of these secrets exists. If one is optional, remove it from \"secrets\" in the file")
	if len(c.Spec.Cache) > 0 {
		c.Spec.Cache = nil
		c.note("The cache is left out, because a job with secrets cannot have one")
	}
	return nil
}

// secretGuards stop a step that uses a secret the job does not have. They come
// after the step's condition, which may test for just that.
func (c *converter) secretGuards(script string) string {
	var out strings.Builder
	for _, name := range slices.Sorted(maps.Keys(c.secrets)) {
		if strings.Contains(script, "${"+secretPrefix+name+"}") {
			fmt.Fprintf(&out, ": \"${%s:?the job has no such secret}\"\n", secretPrefix+name)
		}
	}
	return out.String()
}

// loader keeps a file that a step wrote from replacing a secret.
func (c *converter) loader() string {
	skip := "BASHOPTS"
	for _, name := range slices.Sorted(maps.Keys(c.secrets)) {
		skip += " | " + secretPrefix + name
	}
	return strings.Replace(loadFunction, "BASHOPTS", skip, 1)
}

var pullRequestCondition = regexp.MustCompile(`(?i)==\s*'pull_request'|'pull_request'\s*==|github\.base_ref`)

// notePullRequests says that a job with secrets never gets this event.
func (c *converter) notePullRequests() {
	c.note("Pull requests do not start this job, because they never get secrets. To test them, import the job a second time under another name and without --secrets. The steps that need a secret are then left out")
	if len(c.pullRequests) > 0 {
		c.note("Conditions that test for a pull request are never true in this job, so check that it still does its work: %s", strings.Join(c.pullRequests, ", "))
	}
}
