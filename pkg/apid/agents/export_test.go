package agents

import "fmt"

// RunSandboxActionCallbacks is the action delivery loop, for its test.
var RunSandboxActionCallbacks = (*Handler).runSandboxActionCallbacks

// DesktopToolSchema is gregale_desktop's description and input schema with
// steps and text on or off, for its test.
func DesktopToolSchema(steps, text bool) string {
	t := desktopTool(desktopToolOptions{Steps: steps, Text: text})
	return t.Description + fmt.Sprint(t.InputSchema)
}

// DesktopToolSchemaChooseFile is gregale_desktop's description and input
// schema with steps on and choose_file on or off, for its test.
func DesktopToolSchemaChooseFile(chooseFile bool) string {
	t := desktopTool(desktopToolOptions{Steps: true, ChooseFile: chooseFile})
	return t.Description + fmt.Sprint(t.InputSchema)
}

// BrowserToolProperties is gregale_browser's input schema properties with
// the form actions on or off, for its test.
func BrowserToolProperties(form bool) map[string]any {
	return browserTool(false, form).InputSchema["properties"].(map[string]any) //nolint:forcetypeassert // browserTool builds it.
}
