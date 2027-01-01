package journeys

import (
	"net/http"
	"testing"
	"time"
)

// TestFunctionImage deploys a Node (Debian) and a Python (Wolfi) function
// that declare system packages and a build command in their handlers
// (ADR-20261225170000): both run the package's program and read the file the
// command wrote.
func TestFunctionImage(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	project := tg.slug("fnimage")
	functions := []string{"node", "python"}
	for _, name := range functions {
		tg.ownApp(t, project+"-"+name)
	}
	src := fixtureSource(t, "function-image")
	s := newStory(t)

	if !s.step("deploy_project", func(t *testing.T) {
		tg.deploySlots <- struct{}{}
		defer func() { <-tg.deploySlots }()
		res := tg.exec(t, tg.token, t.TempDir(), 2*deployLimit+5*time.Minute, "deploy", "--path", src, "--name", project,
			"--wait", "--timeout", deployLimit.String(), "--yes", "--no-require-authn", "--reason", "e2e-journeys run "+tg.runID)
		if res.exit != 0 {
			t.Fatalf("deploy %s failed (exit %d): %s\n%s", project, res.exit, tg.redact(res.problem()), tg.redact(tail(string(res.stdout)+string(res.stderr), 2000)))
		}
	}) {
		return
	}
	for _, name := range functions {
		s.check(name+"_runs_the_package", func(t *testing.T) {
			eventually(t, name+" answers from its extended image", 2*time.Minute, 2*time.Second, func() (bool, string) {
				r := get(tg.appURL(project+"-"+name) + "/")
				if r.status != http.StatusOK {
					return false, r.String()
				}
				doc := jsonBody(t, r)
				return str(doc, "jq") == "3" && str(doc, "marker") == "built it's here", compact(doc)
			})
		})
	}
}
