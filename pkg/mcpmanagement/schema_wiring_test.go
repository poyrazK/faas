// adr: 20261103193000
package mcpmanagement

import (
	"encoding/json"
	"reflect"
	"sync"
	"testing"
)

func TestSchemaWiringPreservesToolContracts(t *testing.T) {
	for name := range toolsetOf {
		expected, err := json.Marshal(toolOutputSchema(name))
		if err != nil {
			t.Fatal(err)
		}
		actual, err := json.Marshal(registeredToolOutputSchema(name))
		if err != nil {
			t.Fatal(err)
		}
		var want, got any
		if json.Unmarshal(expected, &want) != nil || json.Unmarshal(actual, &got) != nil || !reflect.DeepEqual(want, got) {
			t.Fatalf("schema changed for %s", name)
		}
	}
}

func TestCatalogInlinesOnlySingleUseResultDefinitions(t *testing.T) {
	for _, name := range []string{"gregale_get_plan", "gregale_verify_plan", "gregale_apply_rollback", "gregale_apply_provision"} {
		full := toolSuccessSchema(name, false)
		props := full["properties"].(map[string]any)
		got := toolResponseSchema(name, false)
		defs, _ := got["$defs"].(map[string]any)
		delete(got, "$defs")
		for _, key := range []string{"verification", "recovery"} {
			ref, _ := props[key].(map[string]any)
			if ref["$ref"] != "#/$defs/"+key || defs[key] != nil {
				continue
			}
			// Reconstruct the expected inline constraints independently of
			// the catalog rewrite, then compare the entire result schema.
			if key == "verification" {
				props[key] = verificationSchema(false)
			} else {
				props[key] = map[string]any{"type": "object", "required": []string{"action"}}
			}
		}
		if !reflect.DeepEqual(full, got) {
			t.Fatalf("%s changed constraints when inlining result definitions", name)
		}
	}
	for _, name := range []string{"gregale_get_plan", "gregale_verify_plan", "gregale_apply_rollback"} {
		if toolOutputSchema(name)["$defs"] != nil {
			t.Errorf("%s still lists single-use definitions", name)
		}
	}
	// Provisioning has a nested recovery reference in an anyOf branch.
	if registeredToolOutputSchema("gregale_apply_provision").Defs["recovery"] == nil {
		t.Fatal("lost nested recovery definition")
	}
}

func TestSchemaWiringIsStableAcrossConcurrentConnections(t *testing.T) {
	const name = "gregale_get_saved_plan"
	first := registeredToolOutputSchema(name)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if registeredToolOutputSchema(name) != first {
				t.Error("connection did not share the immutable schema")
			}
		})
	}
	wg.Wait()
	if registeredToolOutputSchema("gregale_get_plan") == first {
		t.Fatal("receipt and saved-review contracts were conflated")
	}
}
