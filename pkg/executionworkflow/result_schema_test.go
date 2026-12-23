package executionworkflow

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCompileAndValidateResultSchema(t *testing.T) {
	schema, err := CompileResultSchema(json.RawMessage(`{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","required":["count"],"properties":{"count":{"type":"integer"}}}`))
	if err != nil {
		t.Fatalf("compile result schema: %v", err)
	}
	if detail := ValidateResult(json.RawMessage(`{"count":3}`), schema); detail != "" {
		t.Fatalf("valid result rejected: %s", detail)
	}
	if detail := ValidateResult(json.RawMessage(`{"count":"three"}`), schema); detail == "" || !strings.Contains(detail, "/count") {
		t.Fatalf("invalid result detail = %q", detail)
	}
	if detail := ValidateResult(nil, schema); detail != "Run did not return a valid JSON result" {
		t.Fatalf("empty result detail = %q", detail)
	}
}

func TestCompileResultSchemaRejectsUnsupportedDraftAndRemoteReferences(t *testing.T) {
	for _, raw := range []string{
		`{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}`,
		`{"$ref":"https://example.com/schema.json"}`,
	} {
		if _, err := CompileResultSchema(json.RawMessage(raw)); err == nil {
			t.Fatalf("unsupported schema was accepted: %s", raw)
		}
	}
}

func TestExactResultNumbers(t *testing.T) {
	for _, tc := range []struct{ schema, valid, invalid string }{
		{`{"maximum":9007199254740992}`, "9007199254740992", "9007199254740993"},
		{`{"const":9007199254740993}`, "9007199254740993", "9007199254740992"},
		{`{"multipleOf":0.01}`, "0.29", "0.290000000000000001"},
	} {
		schema, err := CompileResultSchema(json.RawMessage(tc.schema))
		if err != nil {
			t.Fatal(err)
		}
		if why := ValidateResult(json.RawMessage(tc.valid), schema); why != "" {
			t.Errorf("%s rejected %s: %s", tc.schema, tc.valid, why)
		}
		for _, bad := range []string{tc.invalid, "1e99999999", "1 2"} {
			if ValidateResult(json.RawMessage(bad), schema) == "" {
				t.Errorf("%s accepted %s", tc.schema, bad)
			}
		}
	}
	for _, bad := range []string{`{"maximum":1e99999999}`, `{} {}`} {
		if _, err := CompileResultSchema(json.RawMessage(bad)); err == nil {
			t.Errorf("accepted schema %s", bad)
		}
	}
}
