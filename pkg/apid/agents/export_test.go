package agents

import (
	"fmt"
	"time"
)

func (h *Handler) HasToolHandler(name string) bool {
	return h.toolHandler(name) != nil
}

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

// DesktopToolSchemaHelp is gregale_desktop's description and input schema
// with request_help and type_secret on or off (ADR-20261124075005
// amendment 27).
func DesktopToolSchemaHelp(on bool) string {
	t := desktopTool(desktopToolOptions{Steps: true, Help: on, TypeSecret: on})
	return t.Description + fmt.Sprint(t.InputSchema)
}

// SignA2AChainForTest signs a mission chain extension for app, as an
// outbound send does (slice 5d), for its test.
func SignA2AChainForTest(s *CallbackSigner, app string, depth int, ancestors []string, exp time.Time) string {
	tok, err := s.signA2AChain(a2aChainClaims{Aud: app, Depth: depth, Ancestors: ancestors, Exp: exp})
	if err != nil {
		panic(err)
	}
	return tok
}
