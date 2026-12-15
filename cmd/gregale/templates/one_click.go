package templates

import "sort"

// OneClick is how the console deploys a starter that needs no setup
// (ADR-20261206162856): it uploads the archive WriteTarGz writes, as
// `gregale deploy --template` does. A function starter carries the runtime
// and handler the CLI forces for it; an app starter leaves both empty so the
// build detects them.
type OneClick struct {
	Runtime string
	Handler string
}

// Function reports a function starter: one deployed with a runtime and
// handler rather than built as a web app.
func (o OneClick) Function() bool { return o.Runtime != "" }

// oneClick lists the starters that start with nothing configured: no secret,
// managed database binding, bucket, MCP client access or public-on-purpose
// exception. cmd/gregale's TestOneClickStartersNeedNoSetup holds this list to
// the CLI's requirement tables and function defaults, so a starter that gains
// a requirement fails the build instead of a customer's first deploy.
var oneClick = map[string]OneClick{
	"hello-node":         {},
	"hello-python":       {},
	"hello-go":           {},
	"function-node":      {Runtime: "node22", Handler: "handler.handler"},
	"function-node24":    {Runtime: "node24", Handler: "handler.handler"},
	"function-python":    {Runtime: "python312", Handler: "handler.handler"},
	"function-python313": {Runtime: "python313", Handler: "handler.handler"},
	"function-go":        {Runtime: "go124", Handler: "handler.go"},
}

// OneClickDeploy returns how the console deploys name, or false when the
// starter needs setup first and keeps the CLI path.
func OneClickDeploy(name string) (OneClick, bool) {
	deploy, ok := oneClick[name]
	return deploy, ok
}

// OneClickNames lists the one-click starters, sorted.
func OneClickNames() []string {
	names := make([]string, 0, len(oneClick))
	for name := range oneClick {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
