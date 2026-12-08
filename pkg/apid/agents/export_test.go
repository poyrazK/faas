package agents

import "fmt"

// RunSandboxActionCallbacks is the action delivery loop, for its test.
var RunSandboxActionCallbacks = (*Handler).runSandboxActionCallbacks

// DesktopToolSchema is gregale_desktop's description and input schema with
// steps on or off, for its test.
func DesktopToolSchema(steps bool) string {
	t := desktopTool(steps)
	return t.Description + fmt.Sprint(t.InputSchema)
}
