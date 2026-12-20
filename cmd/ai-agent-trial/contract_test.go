package main

import (
	"github.com/onebox-faas/faas/pkg/agenttrial"
	"github.com/onebox-faas/faas/pkg/mcphosting"
	"os"
	"path/filepath"
	"testing"
)

func TestAgentTrialFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "suite.json")
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write([]byte(`{"order":42,"version":1,"refund_cents":320}`))
	var suite agenttrial.Suite
	if err := loadSuite(path, &suite); err != nil || suite.Cents != 320 {
		t.Fatal(err)
	}
	write([]byte(`{"order":42,"version":1,"refund_cents":320,"tool":"external"}`))
	if loadSuite(path, &suite) == nil {
		t.Fatal("user-supplied tool")
	}
	inputs := agenttrial.ExpectedInputs()
	check := func(want bool) {
		t.Helper()
		var tools []mcphosting.Tool
		for name, schema := range inputs {
			tools = append(tools, mcphosting.Tool{Name: name, InputSchema: schema})
		}
		c, err := mcphosting.NewContract(mcphosting.ProtocolVersion, tools)
		if err != nil {
			t.Fatal(err)
		}
		b, err := mcphosting.MarshalContract(c)
		if err != nil {
			t.Fatal(err)
		}
		write(b)
		if err = checkContract(path); (err == nil) != want {
			t.Fatalf("compatible=%v: %v", want, err)
		}
	}
	check(true)
	inputs["refund"]["required"] = []any{"cents", "order", "idempotency_key"}
	check(true)
	inputs["refund"]["required"] = []any{"order", "cents"}
	check(false)
	delete(inputs, "refund")
	check(false)
}
