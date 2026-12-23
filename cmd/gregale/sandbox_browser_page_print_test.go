package main_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// An element in a cross-origin frame names its frame (ADR-20261128180713 §4).
func TestPrintSandboxBrowserPageFrames(t *testing.T) {
	var out bytes.Buffer
	previous := *main.OsStdout
	*main.OsStdout = &out
	t.Cleanup(func() { *main.OsStdout = previous })

	page, _ := json.Marshal(map[string]any{"url": "https://shop.example/pay", "title": "Pay", "elements": []map[string]any{
		{"ref": 1, "role": "button", "name": "Place order"},
		{"ref": 2, "role": "textbox", "name": "Card number", "frame": "https://js.stripe.com"},
	}})
	main.PrintSandboxBrowserPage(api.SandboxActionResult{Result: page})
	for _, want := range []string{"  [1] button Place order\n", "  [2] textbox Card number (in frame https://js.stripe.com)\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}
