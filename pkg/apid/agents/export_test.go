package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttools"
)

func (h *Handler) HasToolHandler(name string) bool {
	return h.toolHandler(name) != nil
}

// RunSandboxActionCallbacks is the action delivery loop, for its test.
var RunSandboxActionCallbacks = (*Handler).runSandboxActionCallbacks

// DesktopToolSchema is gregale_desktop's description and input schema with
// steps and text on or off, for its test.
func DesktopToolSchema(steps, text bool) string {
	t := agenttools.Desktop(agenttools.DesktopOptions{Steps: steps, Text: text})
	return t.Description + fmt.Sprint(t.InputSchema)
}

// DesktopToolSchemaChooseFile is gregale_desktop's description and input
// schema with steps on and choose_file on or off, for its test.
func DesktopToolSchemaChooseFile(chooseFile bool) string {
	t := agenttools.Desktop(agenttools.DesktopOptions{Steps: true, ChooseFile: chooseFile})
	return t.Description + fmt.Sprint(t.InputSchema)
}

// BrowserToolProperties is gregale_browser's input schema properties with
// the form actions on or off, for its test.
func BrowserToolProperties(form bool) map[string]any {
	return agenttools.Browser(agenttools.BrowserOptions{Form: form}).InputSchema["properties"].(map[string]any) //nolint:forcetypeassert // The catalog builds it.
}

// DesktopToolSchemaHelp is gregale_desktop's description and input schema
// with request_help and type_secret on or off (ADR-20261124075005
// amendment 27).
func DesktopToolSchemaHelp(on bool) string {
	t := agenttools.Desktop(agenttools.DesktopOptions{Steps: true, Help: on, TypeSecret: on})
	return t.Description + fmt.Sprint(t.InputSchema)
}

// CheckContext is checkContext for tests.
var CheckContext = checkContext

// CheckUploaded is checkUploaded for tests.
var CheckUploaded = checkUploaded

// SignA2AChainForTest signs a mission chain extension for app, as an
// outbound send does (slice 5d), for its test.
func SignA2AChainForTest(s *CallbackSigner, app string, depth int, ancestors []string, exp time.Time) string {
	tok, err := s.signA2AChain(a2aChainClaims{Aud: app, Depth: depth, Ancestors: ancestors, Exp: exp})
	if err != nil {
		panic(err)
	}
	return tok
}

// SameExplainer and CleanSuggestedPrompt are for their tests.
var (
	SameExplainer        = sameExplainer
	CleanSuggestedPrompt = cleanSuggestedPrompt
)

// RunPromptFixesOnce does the next step of one due fix.
func (h *Handler) RunPromptFixesOnce(ctx context.Context, store PromptFixStore) {
	h.runPromptFixOnce(ctx, store)
}
