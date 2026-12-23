package main_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// `sandbox session get` shows what a browser session was created with.
func TestPrintSandboxSessionBrowserSettings(t *testing.T) {
	var out bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &out
	t.Cleanup(func() { *main.OsStdout = previous })

	main.PrintSandboxSession(api.Sandbox{
		ID:         "s1",
		State:      "ready",
		Network:    api.SandboxNetwork{Mode: "web", EgressProxy: "us-1"},
		Browser:    true,
		Device:     "iphone-15",
		Viewport:   &api.SandboxViewport{Width: 393, Height: 852, Scale: 3, Mobile: true},
		Locale:     "en-US",
		Timezone:   "America/New_York",
		Labels:     map[string]string{"team": "qa", "app": "shop"},
		Record:     true,
		MaxActions: 40,

		AllowPaymentFrames: true,
	})
	for _, want := range []string{
		"network:     web via proxy us-1\n",
		"browser:     on\n",
		"device:      iphone-15 393x852 @3x\n",
		"locale:      en-US\n",
		"timezone:    America/New_York\n",
		"labels:      app=shop team=qa\n",
		"record:      on\n",
		"max_actions: 40\n",
		"payment_frames: agents may type\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}
