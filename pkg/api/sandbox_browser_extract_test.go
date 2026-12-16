package api_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestValidateSandboxBrowserExtract(t *testing.T) {
	ok := func() *api.SandboxBrowserExtract {
		return &api.SandboxBrowserExtract{IntegrationID: "4f6c2a1e-7d1b-4c2a-9e3f-0a1b2c3d4e5f", Model: "gpt-5-mini",
			Schema: json.RawMessage(`{"type":"object","properties":{"price":{"type":"number"}}}`)}
	}
	deep := `{"type":"object","properties":{"a":` + strings.Repeat(`{"type":"object","properties":{"a":`, 20) + `{}` + strings.Repeat(`}}`, 20) + `}}`
	for _, tc := range []struct {
		name string
		kind string
		mod  func(*api.SandboxBrowserExtract) *api.SandboxBrowserExtract
		want string
	}{
		{"valid", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract { return e }, ""},
		{"selector and instruction", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract {
			e.Selector, e.Instruction = "main .price", "the price"
			return e
		}, ""},
		{"missing", "extract", func(*api.SandboxBrowserExtract) *api.SandboxBrowserExtract { return nil }, "needs extract.integration_id"},
		{"other kind", "snapshot", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract { return e }, "snapshot takes no extract"},
		{"other kind without", "snapshot", func(*api.SandboxBrowserExtract) *api.SandboxBrowserExtract { return nil }, ""},
		{"bad integration", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract { e.IntegrationID = "int_1"; return e }, "integration_id"},
		{"no model", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract { e.Model = ""; return e }, "extract.model"},
		{"model newline", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract { e.Model = "a\nb"; return e }, "extract.model"},
		{"long instruction", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract {
			e.Instruction = strings.Repeat("x", api.SandboxBrowserExtractInstructionMaxChars+1)
			return e
		}, "extract.instruction"},
		{"long selector", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract {
			e.Selector = strings.Repeat("a", api.SandboxBrowserExtractSelectorMaxChars+1)
			return e
		}, "extract.selector"},
		{"no schema", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract { e.Schema = nil; return e }, "extract.schema"},
		{"array schema", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract {
			e.Schema = json.RawMessage(`[]`)
			return e
		}, "extract.schema"},
		{"string top", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract {
			e.Schema = json.RawMessage(`{"type":"string"}`)
			return e
		}, `"type": "object"`},
		{"too big", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract {
			e.Schema = json.RawMessage(`{"type":"object","description":"` + strings.Repeat("x", api.SandboxBrowserExtractSchemaMaxBytes) + `"}`)
			return e
		}, "at most"},
		{"too deep", "extract", func(e *api.SandboxBrowserExtract) *api.SandboxBrowserExtract {
			e.Schema = json.RawMessage(deep)
			return e
		}, "nests deeper"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := api.ValidateSandboxBrowserExtract(tc.kind, tc.mod(ok()))
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("ValidateSandboxBrowserExtract = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExtractTakesNoDialogOrFullPage(t *testing.T) {
	if api.SandboxBrowserDialogKind(api.SandboxBrowserActionExtract) || api.SandboxBrowserTakesFullPage(api.SandboxBrowserActionExtract) {
		t.Fatal("extract takes neither a dialog answer nor a full-page screenshot")
	}
}
