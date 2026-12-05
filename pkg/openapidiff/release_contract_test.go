package openapidiff

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const releaseContractBefore = `{
  "openapi":"3.1.0",
  "paths":{
    "/legacy":{"get":{"responses":{"204":{"description":"ok"}}}},
    "/orders":{"post":{
      "requestBody":{"content":{"application/json":{"schema":{"type":"object","properties":{"currency":{"type":"string","example":"request-example"}}}}}},
      "responses":{"200":{"content":{"application/json":{"schema":{"type":"object","properties":{"id":{"type":"string"}}}}}}}
    }}
  }
}`

const releaseContractAfter = `{
  "openapi":"3.1.0",
  "paths":{
    "/orders":{"post":{
      "requestBody":{"content":{"application/json":{"schema":{"type":"object","required":["currency"],"properties":{"currency":{"type":"string","default":"request-default"}}}}}},
      "responses":{"200":{"content":{"application/json":{"schema":{"type":"object","properties":{"id":{"type":"integer"},"receipt":{"type":"string"}}}}}}}
    }}
  }
}`

func TestDeploymentContractChecksStoredRequestAndResponseChanges(t *testing.T) {
	base, target := deploymentContractFixture(t, releaseContractBefore), deploymentContractFixture(t, releaseContractAfter)
	out := api.ReleaseDiffAPIContract{RequestStatus: api.ReleaseDiffContractUnavailable}
	CompareDeploymentContracts(base, target, true, &out)
	if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount != 3 || out.AdditionCount != 1 || out.UnknownCount != 0 {
		t.Fatalf("unexpected contract changes: %+v", out)
	}
	want := []api.ReleaseDiffContractFinding{
		{Kind: "operation_removed", Method: "GET", Path: "/legacy", Before: "/legacy"},
		{Kind: "property_required", Method: "POST", Path: "/orders", Location: "/requestBody/content/application~1json/schema/required/currency", Before: false, After: true},
		{Kind: "type_change", Method: "POST", Path: "/orders", ResponseStatus: "200", MediaType: "application/json", Location: "properties.id", Before: "string", After: "integer"},
	}
	for _, change := range want {
		if !slices.Contains(out.Breaking, change) {
			t.Errorf("missing change %+v in %+v", change, out.Breaking)
		}
	}
	clean := api.ReleaseDiffAPIContract{}
	CompareDeploymentContracts(base, base, true, &clean)
	if clean.Status != api.ReleaseDiffContractComplete || clean.BreakingCount+clean.AdditionCount+clean.UnknownCount != 0 {
		t.Fatalf("same deployment contract should be unchanged: %+v", clean)
	}
	optional := deploymentContractFixture(t, strings.Replace(releaseContractBefore, `"/orders":{"post":{`,
		`"/orders":{"post":{"parameters":[{"name":"locale","in":"query","schema":{"type":"string"}}],`, 1))
	clean = api.ReleaseDiffAPIContract{}
	CompareDeploymentContracts(base, optional, true, &clean)
	if clean.Status != api.ReleaseDiffContractComplete || clean.BreakingCount != 0 ||
		!slices.Contains(clean.Additions, api.ReleaseDiffContractFinding{Kind: "compatible_request_change", Method: "POST", Path: "/orders"}) {
		t.Fatalf("optional request input was lost: %+v", clean)
	}
}

func TestDeploymentContractPreservesIncompleteEvidence(t *testing.T) {
	base, target := deploymentContractFixture(t, releaseContractBefore), deploymentContractFixture(t, releaseContractAfter)
	for _, spec := range []**Spec{&base, &target} {
		raw, _, err := MarshalSnapshot(*spec)
		if err != nil {
			t.Fatal(err)
		}
		*spec, err = UnmarshalSnapshot(raw)
		if err != nil {
			t.Fatal(err)
		}
	}
	out := api.ReleaseDiffAPIContract{RequestStatus: api.ReleaseDiffContractUnavailable}
	CompareDeploymentContracts(base, target, false, &out)
	if out.Status != api.ReleaseDiffContractPartial || out.RequestStatus != api.ReleaseDiffContractUnavailable || out.BreakingCount != 2 {
		t.Fatalf("legacy snapshot claimed request evidence: %+v", out)
	}

	base = deploymentContractFixture(t, releaseContractBefore)
	target = deploymentContractFixture(t, `{"openapi":"3.1.0","paths":{"/orders":{"post":{"responses":{"200":{"$ref":"#/components/responses/Missing"}}}}}}`)
	out = api.ReleaseDiffAPIContract{}
	CompareDeploymentContracts(base, target, true, &out)
	if !slices.Contains(out.Unknowns, api.ReleaseDiffContractFinding{Kind: "response_comparison_incomplete", Path: "/orders", Method: "POST", ResponseStatus: "200"}) {
		t.Fatalf("unresolved response should stay unknown: %+v", out)
	}
	if out.BreakingCount != 1 || out.Breaking[0].Kind != "operation_removed" || out.Breaking[0].Path != "/legacy" {
		t.Fatalf("unresolved response reported a false removal: %+v", out.Breaking)
	}
	if _, err := LoadDeploymentContract([]byte(`{"openapi":"3.1.0","paths":{"/orders":{"$ref":"#/components/pathItems/Orders"}}}`)); err == nil {
		t.Fatal("unresolved path item cannot establish an operation removal")
	}
}

func TestDeploymentContractIgnoresResponseExtensionsAndComparesTRACE(t *testing.T) {
	const before = `{
	  "openapi":"3.1.0",
	  "info":{"title":"Review fixture","version":"1"},
	  "paths":{
	    "/orders":{"get":{"responses":{"200":{"description":"ok"},"x-owner":"platform"}}},
	    "/ping":{"trace":{"responses":{"200":{"description":"ok"}}}}
	  }
	}`
	after := strings.Replace(before, `,"x-owner":"platform"`, "", 1)
	after = strings.Replace(after, `"/ping":{"trace":{"responses":{"200":{"description":"ok"}}}}`,
		`"/ping":{"trace":{"responses":{"204":{"description":"ok"}}}}`, 1)
	baseline, target := deploymentContractFixture(t, before), deploymentContractFixture(t, after)

	// Older response snapshots may have retained extension keys as responses.
	baseline.Paths["/orders"].Methods["get"].Responses["x-owner"] = &Response{}
	var result api.ReleaseDiffAPIContract
	CompareDeploymentContracts(baseline, target, true, &result)
	if result.Status != api.ReleaseDiffContractComplete || result.BreakingCount != 1 ||
		result.Breaking[0].Kind != "response_removed" || result.Breaking[0].Path != "/ping" ||
		result.Breaking[0].Method != "TRACE" || result.Breaking[0].ResponseStatus != "200" {
		t.Fatalf("unexpected contract changes: %+v", result)
	}
}

func TestDeploymentContractMatchesRenamedPathParameters(t *testing.T) {
	document := func(path, name, kind, style string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","components":{"parameters":{"Order":{"name":%q,"in":"path",
				"required":true,"style":%q,"schema":{"type":%q}}}},
			"paths":{%q:{"parameters":[{"$ref":"#/components/parameters/Order"}],
				"get":{"responses":{"204":{"description":"ok"}}}}}
		}`, name, style, kind, path))
	}
	const beforePath, afterPath = "/orders/order-{id}.json", "/orders/order-{orderId}.json"
	const location = "/parameters/path/orderId"
	for _, tc := range []struct {
		name, before, after, style string
		breaking, unknown          string
	}{
		{name: "rename", before: "number", after: "number", style: "simple"},
		{name: "narrowing", before: "number", after: "integer", style: "simple", breaking: "accepted_type_narrowed"},
		{name: "matrix serialization", before: "number", after: "number", style: "matrix", unknown: "parameter_serialization_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := document(beforePath, "id", tc.before, tc.style)
			after := document(afterPath, "orderId", tc.after, tc.style)
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(before, after, true, &out)
			if out.AdditionCount != 0 || before.Paths[beforePath] == nil || before.Paths[afterPath] != nil {
				t.Fatalf("route rename produced an addition or mutated the baseline: %+v", out)
			}
			if tc.breaking != "" {
				if out.BreakingCount != 1 || out.Breaking[0].Kind != tc.breaking || out.Breaking[0].Path != afterPath || out.Breaking[0].Location != location+"/schema" {
					t.Fatalf("wrong breaking finding: %+v", out)
				}
			} else if out.BreakingCount != 0 {
				t.Fatalf("route rename produced a break: %+v", out)
			}
			if tc.unknown != "" {
				if out.Status != api.ReleaseDiffContractPartial || out.UnknownCount != 1 || out.Unknowns[0].Kind != tc.unknown {
					t.Fatalf("wrong serialization finding: %+v", out)
				}
			} else if out.Status != api.ReleaseDiffContractComplete || out.UnknownCount != 0 {
				t.Fatalf("expected complete result: %+v", out)
			}
		})
	}
}

func TestDeploymentContractUsesEffectiveResponseSchemas(t *testing.T) {
	stringResponse := `{"description":"ok","content":{"application/json":{"schema":{"type":"string"}}}}`
	integerResponse := `{"description":"ok","content":{"application/json":{"schema":{"type":"integer"}}}}`
	document := func(responses string) string {
		return `{"openapi":"3.1.0","info":{"title":"Orders","version":"1"},"paths":{"/orders":{"get":{"responses":{` + responses + `}}}}}`
	}
	ranged := `"2XX":` + stringResponse
	redundant := ranged + `,"200":` + stringResponse
	override := ranged + `,"200":` + integerResponse
	fallback := `"default":` + stringResponse
	allRanges := `"1XX":` + stringResponse + `,"2XX":` + stringResponse + `,"3XX":` + stringResponse + `,"4XX":` + stringResponse + `,"5XX":` + stringResponse
	for _, tc := range []struct {
		name, baseline, target, breakingStatus string
	}{
		{name: "redundant exact removed", baseline: redundant, target: ranged},
		{name: "redundant exact added", baseline: ranged, target: redundant},
		{name: "exact overrides range", baseline: ranged, target: override, breakingStatus: "200"},
		{name: "removing exact restores range", baseline: override, target: ranged, breakingStatus: "200"},
		{name: "range overrides default", baseline: fallback, target: fallback + `,"4XX":` + integerResponse, breakingStatus: "4XX"},
		{name: "exact overrides default", baseline: fallback, target: fallback + `,"404":` + integerResponse, breakingStatus: "404"},
		{name: "all ranges cover default", baseline: fallback, target: allRanges},
	} {
		t.Run(tc.name, func(t *testing.T) {
			left := deploymentContractFixture(t, document(tc.baseline))
			right := deploymentContractFixture(t, document(tc.target))
			var result api.ReleaseDiffAPIContract
			CompareDeploymentContracts(left, right, true, &result)
			if result.Status != api.ReleaseDiffContractComplete || result.AdditionCount != 0 {
				t.Fatalf("unexpected classification: %+v", result)
			}
			if tc.breakingStatus == "" {
				if result.BreakingCount != 0 {
					t.Fatalf("equivalent responses reported a break: %+v", result.Breaking)
				}
			} else if result.BreakingCount != 1 || result.Breaking[0].Kind != "type_change" || result.Breaking[0].ResponseStatus != tc.breakingStatus {
				t.Fatalf("effective response change was lost: %+v", result.Breaking)
			}
		})
	}
}

func TestDeploymentContractIgnoresPathsExtensions(t *testing.T) {
	const original = `{"openapi":"3.1.0","info":{"title":"Orders","version":"1"},"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok"}}}}}}`
	before := deploymentContractFixture(t, original)
	for _, extension := range []string{`"platform"`, `{"team":"platform"}`} {
		after := deploymentContractFixture(t, strings.Replace(original, `"paths":{`, `"paths":{"x-owner":`+extension+`,`, 1))
		var result api.ReleaseDiffAPIContract
		CompareDeploymentContracts(before, after, true, &result)
		if len(after.Paths) != 1 || result.Status != api.ReleaseDiffContractComplete || result.BreakingCount+result.AdditionCount+result.UnknownCount != 0 {
			t.Fatalf("Paths extension affected the contract: %+v", result)
		}
	}
}

func TestDeploymentContractUsesEffectiveResponseMedia(t *testing.T) {
	stringSchema := `{"schema":{"type":"string"}}`
	integerSchema := `{"schema":{"type":"integer"}}`
	document := func(content string) string {
		return `{"openapi":"3.1.0","info":{"title":"Orders","version":"1"},"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{` + content + `}}}}}}}`
	}
	ranged := `"application/*":` + stringSchema
	redundant := ranged + `,"application/json":` + stringSchema
	override := ranged + `,"application/json":` + integerSchema
	fallback := `"*/*":` + stringSchema
	for _, tc := range []struct {
		name, baseline, target, kind, location string
	}{
		{name: "redundant exact removed", baseline: redundant, target: ranged},
		{name: "redundant exact added", baseline: ranged, target: redundant},
		{name: "exact overrides range", baseline: ranged, target: override, kind: "type_change"},
		{name: "removing exact restores range", baseline: override, target: ranged, kind: "type_change"},
		{name: "range overrides fallback", baseline: fallback, target: fallback + `,"application/*":` + integerSchema, kind: "type_change"},
		{name: "case does not change coverage", baseline: `"APPLICATION/JSON":` + stringSchema, target: `"application/json":` + stringSchema},
		{name: "uncovered media removed", baseline: `"application/json":` + stringSchema, target: `"text/plain":` + stringSchema, kind: "field_removed", location: "application/json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			left := deploymentContractFixture(t, document(tc.baseline))
			right := deploymentContractFixture(t, document(tc.target))
			var result api.ReleaseDiffAPIContract
			CompareDeploymentContracts(left, right, true, &result)
			wantAdditions := 0
			if tc.kind == "field_removed" {
				wantAdditions = 1
			}
			if result.Status != api.ReleaseDiffContractComplete || result.AdditionCount != wantAdditions {
				t.Fatalf("unexpected classification: %+v", result)
			}
			if tc.kind == "" {
				if result.BreakingCount != 0 {
					t.Fatalf("equivalent media coverage reported a break: %+v", result.Breaking)
				}
			} else if result.BreakingCount != 1 || result.Breaking[0].Kind != tc.kind || result.Breaking[0].Location != tc.location {
				t.Fatalf("effective media change was lost: %+v", result.Breaking)
			}
		})
	}
	for _, tc := range []struct {
		name, opaque, changed string
		wantBreaks            int
	}{
		{name: "independent type", opaque: "text/plain", changed: "application/json", wantBreaks: 1},
		{name: "independent subtype", opaque: "text/plain", changed: "text/html", wantBreaks: 1},
		{name: "overlapping exact type", opaque: "application/json", changed: "application/json"},
		{name: "overlapping declared range", opaque: "text/*", changed: "text/html"},
		{name: "overlapping comparison range", opaque: "text/plain", changed: "text/*"},
		{name: "overlapping fallback", opaque: "text/plain", changed: "*/*"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseline := fmt.Sprintf("%q:%s", tc.changed, stringSchema)
			target := fmt.Sprintf("%q:%s,%q:%s", tc.changed, integerSchema, tc.opaque+"; charset=utf-8", stringSchema)
			for _, reverse := range []bool{false, true} {
				left := deploymentContractFixture(t, document(baseline))
				right := deploymentContractFixture(t, document(target))
				if reverse {
					left, right = right, left
				}
				var result api.ReleaseDiffAPIContract
				CompareDeploymentContracts(left, right, true, &result)
				if result.Status != api.ReleaseDiffContractPartial || result.AdditionCount != 0 || result.BreakingCount != tc.wantBreaks ||
					result.UnknownCount != 1 || result.Unknowns[0].MediaType != tc.opaque || result.Unknowns[0].Location != tc.opaque ||
					(tc.wantBreaks != 0 && result.Breaking[0].Kind != "type_change") {
					t.Fatalf("unexpected media comparison: %+v", result)
				}
			}
		})
	}

	left := deploymentContractFixture(t, document(ranged))
	right := deploymentContractFixture(t, document(ranged+`,"application/json":{}`))
	var result api.ReleaseDiffAPIContract
	CompareDeploymentContracts(left, right, true, &result)
	if result.Status != api.ReleaseDiffContractPartial || result.BreakingCount != 0 || result.AdditionCount != 0 ||
		!slices.Contains(result.Unknowns, api.ReleaseDiffContractFinding{
			Kind: "response_comparison_incomplete", Method: "GET", Path: "/orders", ResponseStatus: "200", MediaType: "application/json", Location: "application/json",
		}) {
		t.Fatalf("undeclared override schema should stay unknown: %+v", result)
	}
}

func TestDeploymentContractKeepsResponseMediaFindingsIndependent(t *testing.T) {
	document := func(jsonSchema, problemSchema string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","info":{"title":"Orders","version":"1"},
			"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":%s},
				"application/problem+json":{"schema":%s}
			}}}}}}
		}`, jsonSchema, problemSchema))
	}
	const empty = `{"type":"object"}`
	const withID = `{"type":"object","properties":{"id":{"type":"string"}}}`
	const requiredID = `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`

	var result api.ReleaseDiffAPIContract
	CompareDeploymentContracts(document(withID, empty), document(empty, withID), true, &result)
	if result.Status != api.ReleaseDiffContractComplete || result.BreakingCount != 1 || result.AdditionCount != 1 ||
		result.Breaking[0].Kind != "field_removed" || result.Breaking[0].Location != "properties.id" || result.Breaking[0].MediaType != "application/json" ||
		result.Additions[0].Kind != "property_added" || result.Additions[0].Location != "properties.id" || result.Additions[0].MediaType != "application/problem+json" {
		t.Fatalf("response findings must remain independent per media type: %+v", result)
	}

	result = api.ReleaseDiffAPIContract{}
	CompareDeploymentContracts(document(withID, withID), document(empty, empty), true, &result)
	if result.BreakingCount != 2 || result.Breaking[0].MediaType != "application/json" || result.Breaking[1].MediaType != "application/problem+json" {
		t.Fatalf("both removals must identify their media type: %+v", result)
	}

	result = api.ReleaseDiffAPIContract{}
	CompareDeploymentContracts(document(empty, empty), document(requiredID, empty), true, &result)
	if result.BreakingCount != 0 || result.AdditionCount != 1 || result.Additions[0].Kind != "property_added" ||
		result.Additions[0].MediaType != "application/json" {
		t.Fatalf("a new required response field should produce one compatible addition: %+v", result)
	}
}

func TestDeploymentContractResolvesResponseReferencesForAdditions(t *testing.T) {
	document := func(component, response string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","info":{"title":"Orders","version":"1"},
			"components":{"schemas":{"Order":%s}},
			"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":%s}
			}}}}}}
		}`, component, response))
	}
	const order = `{"type":"object","properties":{"id":{"type":"string"}}}`
	const withReceipt = `{"type":"object","properties":{"id":{"type":"string"},"receipt":{"type":"string"}}}`
	const reference = `{"$ref":"#/components/schemas/Order"}`
	const arrayOfOrders = `{"type":"array","items":` + reference + `}`

	for _, tc := range []struct {
		name, location   string
		baseline, target *Spec
	}{
		{name: "component addition", location: "properties.receipt", baseline: document(order, reference), target: document(withReceipt, reference)},
		{name: "array item component addition", location: "items.properties.receipt", baseline: document(order, arrayOfOrders), target: document(withReceipt, arrayOfOrders)},
		{name: "inline equivalent", baseline: document(order, reference), target: document(order, order)},
		{name: "referenced equivalent", baseline: document(order, order), target: document(order, reference)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(tc.baseline, tc.target, true, &out)
			if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount != 0 || out.UnknownCount != 0 {
				t.Fatalf("unexpected response classification: %+v", out)
			}
			if tc.location == "" {
				if out.AdditionCount != 0 {
					t.Fatalf("equivalent schemas produced an addition: %+v", out.Additions)
				}
				return
			}
			want := api.ReleaseDiffContractFinding{Kind: "property_added", Method: "GET", Path: "/orders", ResponseStatus: "200",
				MediaType: "application/json", Location: tc.location}
			if out.AdditionCount != 1 || out.Additions[0] != want {
				t.Fatalf("want one addition %+v, got %+v", want, out.Additions)
			}
		})
	}

	t.Run("recursive schema", func(t *testing.T) {
		const recursive = `{"type":"object","properties":{"next":` + reference + `}}`
		spec := document(recursive, reference)
		if findings := CompareAdditive(spec, spec); len(findings) != 0 {
			t.Fatalf("identical recursive schemas produced additions: %+v", findings)
		}
	})
}

func TestDeploymentContractComparesRecursiveResponses(t *testing.T) {
	document := func(schema string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","components":{"schemas":{"Node":%s}},
			"paths":{"/catalog":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":{"$ref":"#/components/schemas/Node"}}
			}}}}}}
		}`, schema))
	}
	const node = `{"type":"object","properties":{"id":{"type":"string"},"children":{"type":"array","items":{"$ref":"#/components/schemas/Node"}}}`
	base := document(node + `,"required":["id"]}`)
	withLabel := strings.Replace(node, `"properties":{`, `"properties":{"label":{"type":"string"},`, 1)
	for _, tc := range []struct {
		name, schema, kind, location string
		breaking                     bool
	}{
		{name: "unchanged", schema: node + `,"required":["id"]}`},
		{name: "removed guarantee", schema: node + "}", kind: "required_removed", location: "properties.id", breaking: true},
		{name: "added guarantee", schema: node + `,"required":["id","label"]}`, kind: "optional_to_required", location: "properties.label"},
		{name: "added property", schema: withLabel + `,"required":["id"]}`, kind: "property_added", location: "properties.label"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(base, document(tc.schema), true, &out)
			if out.Status != api.ReleaseDiffContractComplete || out.UnknownCount != 0 {
				t.Fatalf("recursive response comparison lost coverage: %+v", out)
			}
			findings := append(out.Breaking, out.Additions...)
			if tc.kind == "" {
				if len(findings) != 0 {
					t.Fatalf("unchanged recursive schema produced findings: %+v", findings)
				}
			} else if len(findings) != 1 || findings[0].Kind != tc.kind || findings[0].Location != tc.location ||
				(out.BreakingCount == 1) != tc.breaking {
				t.Fatalf("expected one %s at %s: %+v", tc.kind, tc.location, out)
			}
		})
	}
}

func TestDeploymentContractHandlesReferenceSiblings(t *testing.T) {
	document := func(version, response, textType string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":%q,"info":{"title":"Orders","version":"1"},
			"components":{"schemas":{"Order":{"type":"object","properties":{"id":{"type":"string"}}}}},
			"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":%s},
				"text/plain":{"schema":{"type":%q}}
			}}}}}}
		}`, version, response, textType))
	}
	const ref = `{"$ref":"#/components/schemas/Order"}`
	const constrained = `{"$ref":"#/components/schemas/Order","required":["id"]}`
	const annotated = `{"$ref":"#/components/schemas/Order","description":"An order"}`
	for _, tc := range []struct {
		name, version, baseline, target string
		snapshot, incomplete            bool
	}{
		{name: "constraint removed", version: "3.1.0", baseline: constrained, target: ref, incomplete: true},
		{name: "constraint added", version: "3.1.0", baseline: ref, target: constrained, incomplete: true},
		{name: "annotation", version: "3.1.0", baseline: annotated, target: ref},
		{name: "OpenAPI 3.0", version: "3.0.3", baseline: constrained, target: ref},
		{name: "retained reference", version: "3.1.0", baseline: constrained, target: ref, snapshot: true, incomplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseline := document(tc.version, tc.baseline, "string")
			target := document(tc.version, tc.target, "integer")
			var out api.ReleaseDiffAPIContract
			if tc.snapshot {
				for _, spec := range []**Spec{&baseline, &target} {
					raw, _, err := MarshalSnapshot(*spec)
					if err != nil {
						t.Fatal(err)
					}
					*spec, err = UnmarshalSnapshot(raw)
					if err != nil {
						t.Fatal(err)
					}
				}
				out.RequestStatus = api.ReleaseDiffContractUnavailable
			}
			CompareDeploymentContracts(baseline, target, !tc.snapshot, &out)
			if out.BreakingCount != 1 || out.Breaking[0].Kind != "type_change" || out.Breaking[0].MediaType != "text/plain" || out.AdditionCount != 0 {
				t.Fatalf("unrelated text response change must remain visible: %+v", out)
			}
			if tc.incomplete {
				if out.Status != api.ReleaseDiffContractPartial || out.UnknownCount != 1 ||
					out.Unknowns[0].Kind != "response_comparison_incomplete" || out.Unknowns[0].MediaType != "application/json" {
					t.Fatalf("reference should make only its media type incomplete: %+v", out)
				}
			} else if out.Status != api.ReleaseDiffContractComplete || out.UnknownCount != 0 {
				t.Fatalf("reference should be comparable: %+v", out)
			}
		})
	}
}

func TestDeploymentContractReportsUnverifiedReferenceScopes(t *testing.T) {
	document := func(response, components, textType string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","components":{"schemas":%s},
			"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":%s},
				"text/plain":{"schema":{"type":%q}}
			}}}}}}
		}`, components, response, textType))
	}
	for _, tc := range []struct {
		name, response, before, after string
	}{
		{
			name:     "fragment within a nested resource",
			response: `{"$ref":"#/components/schemas/Envelope"}`,
			before:   `{"Envelope":{"$id":"https://example.invalid/envelope","properties":{"item":{"$ref":"#/components/schemas/Item"}}},"Item":{"type":"string"}}`,
			after:    `{"Envelope":{"$id":"https://example.invalid/envelope","properties":{"item":{"$ref":"#/components/schemas/Item"}}},"Item":{"type":"integer"}}`,
		},
		{
			name:     "dynamic reference to a bundled resource",
			response: `{"$dynamicRef":"https://example.invalid/order#shape"}`,
			before:   `{"Order":{"$id":"https://example.invalid/order","$dynamicAnchor":"shape","type":"object","required":["id"]}}`,
			after:    `{"Order":{"$id":"https://example.invalid/order","$dynamicAnchor":"shape","type":"object"}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := document(tc.response, tc.before, "string")
			target := document(tc.response, tc.after, "integer")
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(base, target, true, &out)
			if out.Status != api.ReleaseDiffContractPartial || out.UnknownCount != 1 ||
				out.Unknowns[0].Kind != "response_comparison_incomplete" || out.Unknowns[0].MediaType != "application/json" ||
				out.BreakingCount != 1 || out.Breaking[0].Kind != "type_change" || out.Breaking[0].MediaType != "text/plain" ||
				out.AdditionCount != 0 {
				t.Fatalf("unverified reference should affect only its media type: %+v", out)
			}
		})
	}
}

func TestDeploymentContractIgnoresInactiveConditionals(t *testing.T) {
	document := func(required bool, branch string) *Spec {
		requiredKeyword := ""
		if required {
			requiredKeyword = `,"required":["id"]`
		}
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0",
			"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":{"type":"object","properties":{"id":{"type":"string"}}%s%s}}
			}}}}}}
		}`, requiredKeyword, branch))
	}
	base := document(true, `,"then":{"$ref":"#/components/schemas/Missing"}`)
	target := document(false, `,"else":{"$ref":"#/components/schemas/AlsoMissing"}`)
	var out api.ReleaseDiffAPIContract
	CompareDeploymentContracts(base, target, true, &out)
	if out.Status != api.ReleaseDiffContractComplete || out.UnknownCount != 0 || out.AdditionCount != 0 ||
		out.BreakingCount != 1 || out.Breaking[0].Kind != "required_removed" || out.Breaking[0].Location != "properties.id" {
		t.Fatalf("inactive branches should not hide a removed response guarantee: %+v", out)
	}
}

func TestDeploymentContractRetainsOpaqueTypeAndItemChanges(t *testing.T) {
	document := func(schema string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","info":{"title":"Orders","version":"1"},
			"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":%s}
			}}}}}}
		}`, schema))
	}
	for _, tc := range []struct {
		name, baseline, target string
		unknown, location      string
		additions              int
	}{
		{name: "response type alternatives", baseline: `{"type":["string","integer"]}`, target: `{"type":["string","boolean"]}`, unknown: "unsupported_schema_change"},
		{name: "single type removed", baseline: `{"type":["string"]}`, target: `{}`, unknown: "unsupported_schema_change", location: "type"},
		{name: "items on a string response", baseline: `{"type":"string","items":{"type":"string"}}`, target: `{"type":"string","items":{"type":"integer"}}`},
		{name: "array keywords on a union without arrays", baseline: `{"type":["string","object"],"items":{"$ref":"#/components/schemas/Missing"},"minItems":1}`, target: `{"type":["string","object"],"contains":{"type":"number"},"maxItems":2}`},
		{name: "items on an array alternative", baseline: `{"type":["string","array"],"items":true}`, target: `{"type":["string","array"],"items":false}`, unknown: "unsupported_schema_change", location: "items"},
		{name: "an object item schema is removed", baseline: `{"type":"array","items":{"type":"integer"}}`, target: `{"type":"array"}`, unknown: "unsupported_schema_change", location: "items"},
		{name: "an object item schema is added", baseline: `{"type":"array"}`, target: `{"type":"array","items":{"type":"integer"}}`, additions: 1},
		{name: "evaluated object items are added", baseline: `{"type":"array","unevaluatedItems":false}`, target: `{"type":"array","items":{"type":"integer"},"unevaluatedItems":false}`, unknown: "unsupported_schema_change", location: "items"},
		{name: "evaluated object items are removed", baseline: `{"type":"array","items":{},"unevaluatedItems":false}`, target: `{"type":"array","unevaluatedItems":false}`, unknown: "unsupported_schema_change", location: "items"},
		{name: "boolean array items", baseline: `{"type":"array","items":false}`, target: `{"type":"array","items":true}`, unknown: "unsupported_schema_change", location: "items"},
		{name: "evaluated boolean items are removed", baseline: `{"type":"array","items":true,"unevaluatedItems":false}`, target: `{"type":"array","unevaluatedItems":false}`, unknown: "unsupported_schema_change", location: "items"},
		{name: "evaluated items inside an alternative", baseline: `{"type":"array","anyOf":[{"items":true}],"unevaluatedItems":false}`, target: `{"type":"array","anyOf":[{}],"unevaluatedItems":false}`, unknown: "unsupported_union_change"},
		{name: "boolean alternative", baseline: `{"anyOf":[false,{"type":"integer"}]}`, target: `{"anyOf":[true,{"type":"integer"}]}`, unknown: "unsupported_union_change"},
		{name: "equivalent boolean alternatives", baseline: `{"oneOf":[true,false]}`, target: `{"oneOf":[{},{"not":{}}]}`},
		{name: "reordered allOf branches", baseline: `{"allOf":[{"type":"string"},{"minLength":1}]}`, target: `{"allOf":[{"minLength":1},{"type":["string"]}]}`},
		{name: "changed allOf branch", baseline: `{"allOf":[{"type":"string"},{"minLength":1}]}`, target: `{"allOf":[{"minLength":2},{"type":"string"}]}`, unknown: "unsupported_schema_change"},
		{name: "reordered type alternatives", baseline: `{"type":["string","integer","null"]}`, target: `{"type":["null","integer","string"]}`},
		{name: "reordered nullable type", baseline: `{"type":["null","string"]}`, target: `{"type":["string","null"]}`},
		{name: "singleton type", baseline: `{"type":["string"]}`, target: `{"type":"string"}`},
		{name: "unconstrained boolean items", baseline: `{"type":"array"}`, target: `{"type":"array","items":true}`},
		{name: "unconstrained object items", baseline: `{"type":"array","items":{}}`, target: `{"type":"array"}`},
		{name: "equivalent evaluated items", baseline: `{"type":"array","items":true,"unevaluatedItems":false}`, target: `{"type":"array","items":{},"unevaluatedItems":false}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(document(tc.baseline), document(tc.target), true, &out)
			if out.BreakingCount != 0 || out.AdditionCount != tc.additions {
				t.Fatalf("expected %d compatible additions and no breaking changes: %+v", tc.additions, out)
			}
			if tc.unknown == "" {
				if out.UnknownCount != 0 || out.Status != api.ReleaseDiffContractComplete {
					t.Fatalf("equivalent schemas should compare without findings: %+v", out)
				}
			} else if out.Status != api.ReleaseDiffContractPartial || out.UnknownCount != 1 ||
				out.Unknowns[0].Kind != tc.unknown || out.Unknowns[0].MediaType != "application/json" ||
				out.Unknowns[0].Location != tc.location {
				t.Fatalf("expected %s at %q: %+v", tc.unknown, tc.location, out)
			}
		})
	}
}

func TestDeploymentContractScopesEvaluatedItemsToResponse(t *testing.T) {
	document := func(order, audit, components string) *Spec {
		operation := func(schema string) string {
			return fmt.Sprintf(`{"get":{"responses":{"200":{"description":"ok","content":{"application/json":{"schema":%s}}}}}}`, schema)
		}
		return deploymentContractFixture(t, fmt.Sprintf(`{"openapi":"3.1.0","paths":{"/orders":%s,"/audit":%s},"components":%s}`,
			operation(order), operation(audit), components))
	}
	const items = `{"type":"array","items":true}`
	const array = `{"type":"array"}`
	const referencedArray = `{"anyOf":[{"$ref":"#/components/schemas/OrderArray"}],"unevaluatedItems":false}`
	const composedArray = `{"allOf":[{"$ref":"#/components/schemas/OrderArray"}],"unevaluatedItems":false}`
	const sharedReference = `{"anyOf":[{"type":"object","properties":{
		"unrestricted":{"$ref":"#/components/schemas/OrderArray"},
		"closed":{"anyOf":[{"$ref":"#/components/schemas/OrderArray"}],"unevaluatedItems":false}
	}}]}`
	const componentWithItems = `{"schemas":{"OrderArray":{"type":"array","items":true}}}`
	const componentWithoutItems = `{"schemas":{"OrderArray":{"type":"array"}}}`
	for _, tc := range []struct {
		name           string
		before, after  *Spec
		wantPath, kind string
		repetitions    int
	}{
		{
			name:   "example data",
			before: document(items, array, `{}`),
			after:  document(items, array, `{"examples":{"sample":{"value":{"unevaluatedItems":false}}}}`),
		},
		{
			name:     "independent operation",
			before:   document(items, array, `{}`),
			after:    document(items, `{"type":"array","unevaluatedItems":false}`, `{}`),
			wantPath: "/audit", kind: "unsupported_schema_change",
		},
		{
			name:     "referenced alternative on the same array instance",
			before:   document(referencedArray, array, componentWithItems),
			after:    document(referencedArray, array, componentWithoutItems),
			wantPath: "/orders", kind: "unsupported_union_change",
		},
		{
			name:     "referenced allOf on the same array instance",
			before:   document(composedArray, array, componentWithItems),
			after:    document(composedArray, array, componentWithoutItems),
			wantPath: "/orders", kind: "unsupported_schema_change",
		},
		{
			name:   "stable allOf reference",
			before: document(composedArray, array, componentWithItems),
			after:  document(composedArray, array, componentWithItems),
		},
		{
			name:        "a sibling reference must be compared in its own context",
			before:      document(sharedReference, array, componentWithItems),
			after:       document(sharedReference, array, componentWithoutItems),
			wantPath:    "/orders",
			kind:        "unsupported_union_change",
			repetitions: 128,
		},
		{
			name:   "a property applies to a different instance",
			before: document(`{"type":"object","anyOf":[{"properties":{"labels":{"type":"array","items":true}}}],"unevaluatedItems":false}`, array, `{}`),
			after:  document(`{"type":"object","anyOf":[{"properties":{"labels":{"type":"array"}}}],"unevaluatedItems":false}`, array, `{}`),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for range max(1, tc.repetitions) {
				var out api.ReleaseDiffAPIContract
				CompareDeploymentContracts(tc.before, tc.after, true, &out)
				if out.BreakingCount != 0 || out.AdditionCount != 0 {
					t.Fatalf("expected no confirmed change: %+v", out)
				}
				if tc.wantPath == "" {
					if out.UnknownCount != 0 || out.Status != api.ReleaseDiffContractComplete {
						t.Fatalf("expected no response changes: %+v", out)
					}
				} else if out.UnknownCount != 1 || out.Status != api.ReleaseDiffContractPartial ||
					out.Unknowns[0].Path != tc.wantPath || out.Unknowns[0].Kind != tc.kind {
					t.Fatalf("expected a single %s at %q: %+v", tc.kind, tc.wantPath, out)
				}
			}
		})
	}
}

func TestDeploymentContractClassifiesNewPropertiesAgainstBaseline(t *testing.T) {
	document := func(schema string) string {
		return fmt.Sprintf(`{"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{
			"200":{"description":"ok","content":{"application/json":{"schema":%s}}}
		}}}}}`, schema)
	}
	const baselineShape = `"type":"object","properties":{"id":{"type":"string"}}`
	const targetShape = `"type":"object","properties":{"id":{"type":"string"},"label":{"type":"string"}}`
	for _, tc := range []struct {
		name, constraint string
		unclassified     bool
	}{
		{name: "open baseline"},
		{name: "explicitly open baseline", constraint: `,"additionalProperties":true`},
		{name: "closed baseline", constraint: `,"additionalProperties":false`, unclassified: true},
		{name: "typed extra properties", constraint: `,"additionalProperties":{"type":"integer"}`, unclassified: true},
		{name: "pattern constrains new property", constraint: `,"patternProperties":{"^label$":{"type":"integer"}}`, unclassified: true},
		{name: "unevaluated properties are forbidden", constraint: `,"unevaluatedProperties":false`, unclassified: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := document("{" + baselineShape + tc.constraint + "}")
			after := document("{" + targetShape + tc.constraint + "}")
			check := func(base, target *Spec, hasDocuments bool) {
				t.Helper()
				var out api.ReleaseDiffAPIContract
				CompareDeploymentContracts(base, target, hasDocuments, &out)
				if tc.unclassified {
					if out.Status != api.ReleaseDiffContractPartial || out.BreakingCount != 0 || out.AdditionCount != 0 || out.UnknownCount != 1 ||
						out.Unknowns[0].Kind != string(SchemaUnknownResponsePropertyAddition) || out.Unknowns[0].Location != "properties.label" {
						t.Fatalf("new property should be unclassified against a constrained baseline: %+v", out)
					}
				} else if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount != 0 || out.UnknownCount != 0 || out.AdditionCount != 1 {
					t.Fatalf("open baseline should permit the addition: %+v", out)
				}
			}
			check(deploymentContractFixture(t, before), deploymentContractFixture(t, after), true)
			if tc.name == "closed baseline" {
				capture := func(document string) *Spec {
					t.Helper()
					spec, err := LoadBytes([]byte(document))
					if err != nil {
						t.Fatal(err)
					}
					raw, _, err := MarshalSnapshot(spec)
					if err != nil {
						t.Fatal(err)
					}
					spec, err = UnmarshalSnapshot(raw)
					if err != nil {
						t.Fatal(err)
					}
					return spec
				}
				check(capture(before), capture(after), false)
			}
		})
	}
}

func TestDeploymentContractNestedFindingsUseParentFirstPaths(t *testing.T) {
	document := func(item string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{
			"200":{"description":"ok","content":{"application/json":{"schema":{
				"type":"object","properties":{"orders":{"type":"array","items":%s}}
			}}}}
		}}}}}`, item))
	}
	from := document(`{"type":"object"}`)
	to := document(`{"type":"object","required":["id"],"properties":{"id":{"type":"integer"}}}`)
	var out api.ReleaseDiffAPIContract
	CompareDeploymentContracts(from, to, true, &out)
	const location = "properties.orders.items.properties.id"
	if out.AdditionCount != 1 || out.BreakingCount != 0 || out.UnknownCount != 0 ||
		out.Additions[0].Kind != "property_added" || out.Additions[0].Location != location {
		t.Fatalf("a required property should produce a single compatible finding at %q: %+v", location, out)
	}

	out = api.ReleaseDiffAPIContract{}
	CompareDeploymentContracts(to, document(`{"type":"object","required":["id"],"properties":{"id":{}}}`), true, &out)
	if out.UnknownCount != 1 || out.Unknowns[0].Location != location+".type" {
		t.Fatalf("nested unknown should use the same parent-first path: %+v", out)
	}
}

func TestDeploymentContractPreservesExactNumericConstraints(t *testing.T) {
	document := func(maximum string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","paths":{"/orders":{"post":{
				"requestBody":{"content":{"application/json":{"schema":{"type":"integer","maximum":%[1]s}}}},
				"responses":{"200":{"description":"ok","content":{"application/json":{"schema":{
					"anyOf":[{"type":"integer","maximum":%[1]s}]
				}}}}}
			}}}
		}`, maximum))
	}
	base := document("9007199254740993.0")
	var out api.ReleaseDiffAPIContract
	CompareDeploymentContracts(base, document("9007199254740992.0"), true, &out)
	if out.Status != api.ReleaseDiffContractPartial || out.BreakingCount != 1 || out.AdditionCount != 0 ||
		out.UnknownCount != 1 || out.Breaking[0].Kind != "numeric_maximum_restricted" ||
		out.Unknowns[0].Kind != "unsupported_union_change" {
		t.Fatalf("both the request and response must observe the exact bound change: %+v", out)
	}

	out = api.ReleaseDiffAPIContract{}
	CompareDeploymentContracts(base, document("90071992547409930e-1"), true, &out)
	if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount+out.AdditionCount+out.UnknownCount != 0 {
		t.Fatalf("equivalent numeric spellings should compare equal: %+v", out)
	}
}

func TestDeploymentContractKeepsLiteralPropertyNamesDistinct(t *testing.T) {
	document := func(properties string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{
				"200":{"description":"ok","content":{"application/json":{"schema":{"type":"object","properties":%s}}}}
			}}}}
		}`, properties))
	}
	from := document(`{"profile":{"type":"object","properties":{"id":{"type":"string"}}}}`)
	to := document(`{"profile":{"type":"object"},"profile.properties.id":{"type":"string"},"profile\\.properties.id":{"type":"string"}}`)
	var out api.ReleaseDiffAPIContract
	CompareDeploymentContracts(from, to, true, &out)
	if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount != 1 || out.AdditionCount != 2 || out.UnknownCount != 0 ||
		out.Breaking[0].Kind != "field_removed" || out.Breaking[0].Location != "properties.profile.properties.id" {
		t.Fatalf("nested removal must not hide the literal additions: %+v", out)
	}
	locations := []string{out.Additions[0].Location, out.Additions[1].Location}
	for _, want := range []string{`properties.profile\.properties\.id`, `properties.profile\\\.properties\.id`} {
		if !slices.Contains(locations, want) {
			t.Fatalf("missing distinct escaped location %q in %q", want, locations)
		}
	}
}

func TestDeploymentContractIgnoresObjectKeywordsOnNonObjects(t *testing.T) {
	document := func(schema string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{
				"200":{"description":"ok","content":{"application/json":{"schema":%s}}}
			}}}}
		}`, schema))
	}
	for _, kind := range []string{`"array"`, `["array","string"]`} {
		before := document(`{"type":` + kind + `,"items":{"type":"string"},"required":["id"],"properties":{"legacy":{"type":"string"}}}`)
		after := document(`{"type":` + kind + `,"items":{"type":"string"},"properties":{"added":{"type":"string"}}}`)
		var out api.ReleaseDiffAPIContract
		CompareDeploymentContracts(before, after, true, &out)
		if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount+out.AdditionCount+out.UnknownCount != 0 {
			t.Fatalf("object-only keywords should not affect %s responses: %+v", kind, out)
		}
	}
	before := document(`{"type":["array","object"],"required":["id"]}`)
	after := document(`{"type":["array","object"]}`)
	var out api.ReleaseDiffAPIContract
	CompareDeploymentContracts(before, after, true, &out)
	if out.BreakingCount != 1 || out.Breaking[0].Kind != "required_removed" {
		t.Fatalf("the object variant still promises the required property: %+v", out)
	}
}

func TestDeploymentContractResponseRequiredGuarantees(t *testing.T) {
	document := func(schema string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{
			"200":{"description":"ok","content":{"application/json":{"schema":%s}}}
		}}}}}`, schema))
	}
	const optional = `{"type":"object","properties":{"id":{"type":"string"}}}`
	const required = `{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`
	var out api.ReleaseDiffAPIContract
	CompareDeploymentContracts(document(optional), document(required), true, &out)
	if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount != 0 || out.AdditionCount != 1 ||
		out.Additions[0].Kind != "optional_to_required" || out.Additions[0].Location != "properties.id" {
		t.Fatalf("requiring an existing response property should strengthen its guarantee: %+v", out)
	}

	out = api.ReleaseDiffAPIContract{}
	CompareDeploymentContracts(document(`{"type":"object","required":["id"]}`), document(`{"type":"object"}`), true, &out)
	if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount != 1 || out.AdditionCount != 0 ||
		out.Breaking[0].Kind != "required_removed" || out.Breaking[0].Location != "properties.id" {
		t.Fatalf("removing a response guarantee should be breaking even for an undeclared property: %+v", out)
	}
}

func TestDeploymentContractIgnoresOpenAPI30WriteOnlyResponseProperties(t *testing.T) {
	document := func(property, required string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.0.4","components":{"schemas":{"Hint":{"type":"string","writeOnly":true}}},
			"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":{"type":"object","properties":{%s}%s}}
			}}}}}}
		}`, property, required))
	}
	for _, tc := range []struct {
		name, schema string
	}{
		{name: "inline", schema: `{"type":"string","writeOnly":true}`},
		{name: "reference", schema: `{"$ref":"#/components/schemas/Hint"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			property := `"requestHint":` + tc.schema
			omitted := document("", "")
			optional := document(property, "")
			required := document(property, `,"required":["requestHint"]`)
			for _, pair := range [][2]*Spec{
				{optional, required}, {required, optional}, {omitted, optional}, {required, omitted},
			} {
				var out api.ReleaseDiffAPIContract
				CompareDeploymentContracts(pair[0], pair[1], true, &out)
				if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount+out.AdditionCount+out.UnknownCount != 0 {
					t.Fatalf("request-only properties should leave the response contract unchanged: %+v", out)
				}
			}
		})
	}
}

func TestDeploymentContractComparesSecurityRequirements(t *testing.T) {
	document := func(requirements string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0",
			"components":{"securitySchemes":{"AccessToken":{"type":"http","scheme":"bearer"}}},
			"paths":{"/orders":{"get":{"security":%s,"responses":{"204":{"description":"ok"}}}}}
		}`, requirements))
	}
	anonymous, authenticated := document(`[]`), document(`[{"AccessToken":[]}]`)
	var out api.ReleaseDiffAPIContract
	CompareDeploymentContracts(anonymous, authenticated, true, &out)
	if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount != 1 || out.AdditionCount != 0 ||
		out.Breaking[0].Kind != "authentication_required" || out.Breaking[0].Location != "/security" {
		t.Fatalf("adding an authentication requirement should be breaking: %+v", out)
	}

	out = api.ReleaseDiffAPIContract{}
	CompareDeploymentContracts(authenticated, anonymous, true, &out)
	if out.Status != api.ReleaseDiffContractPartial || out.RequestStatus != api.ReleaseDiffContractPartial ||
		out.BreakingCount != 0 || out.AdditionCount != 0 || out.UnknownCount != 1 || out.Unknowns[0].Kind != "anonymous_access_added" {
		t.Fatalf("new anonymous access should appear as a security change for review: %+v", out)
	}
}

func TestReleaseContractFindingLimitKeepsAuthenticationRegressions(t *testing.T) {
	findings := make([]api.ReleaseDiffContractFinding, api.ReleaseDiffContractFindingsMax+1)
	for i := range findings {
		findings[i] = api.ReleaseDiffContractFinding{Path: "/a", Kind: "request_comparison_incomplete"}
	}
	findings[len(findings)-1] = api.ReleaseDiffContractFinding{Path: "/z", Kind: "security_requirements_weakened"}
	limited, total := limitReleaseFindings(findings)
	if len(limited) != api.ReleaseDiffContractFindingsMax || total != len(findings) || !limited[0].AuthenticationWeakened() {
		t.Fatalf("authentication regression should survive the finding cap: %d of %d findings, first %+v", len(limited), total, limited[0])
	}
}

func TestDeploymentContractComparesReferencedSubschemas(t *testing.T) {
	document := func(response, component string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","components":{"schemas":{"Value":%s}},
			"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":%s}
			}}}}}}
		}`, component, response))
	}
	const ref = `{"$ref":"#/components/schemas/Value"}`
	const text = `{"type":"string"}`
	const number = `{"type":"integer"}`
	const dictionary = `{"type":"object","additionalProperties":` + ref + `}`
	const tuple = `{"type":"array","prefixItems":[` + ref + `]}`
	const contains = `{"type":"array","contains":` + ref + `}`
	const pattern = `{"type":"object","patternProperties":{"^x-":` + ref + `}}`
	const propertyNames = `{"type":"object","minProperties":1,"propertyNames":` + ref + `}`
	const idName = `{"type":"string","enum":["id"]}`
	const referenceName = `{"type":"string","enum":["reference"]}`
	const nested = `{"anyOf":[` + dictionary + `]}`
	const open = `{"type":"object"}`
	const explicitOpen = `{"type":"object","additionalProperties":true}`
	const evaluated = `{"type":"object","additionalProperties":true,"unevaluatedProperties":false}`
	const unevaluated = `{"type":"object","unevaluatedProperties":false}`
	const unevaluatedProperties = `{"type":"object","unevaluatedProperties":` + ref + `}`
	const unevaluatedItems = `{"type":"array","unevaluatedItems":` + ref + `}`
	const dependent = `{"type":"object","dependentSchemas":{"detail":` + ref + `}}`
	const withID = `{"required":["orderId"]}`
	const withReference = `{"required":["reference"]}`
	const condition = `{"required":["detail"]}`
	const conditionalIf = `{"type":"object","if":` + ref + `,"then":` + withID + `}`
	const conditionalThen = `{"type":"object","if":` + condition + `,"then":` + ref + `}`
	const conditionalElse = `{"type":"object","if":` + condition + `,"else":` + ref + `}`
	for _, tc := range []struct {
		name, before, after, fromComponent, toComponent string
		location, kind                                  string
	}{
		{name: "dictionary values", before: dictionary, after: dictionary, fromComponent: text, toComponent: number, location: "additionalProperties", kind: "unsupported_schema_change"},
		{name: "tuple entries", before: tuple, after: tuple, fromComponent: text, toComponent: number, location: "prefixItems", kind: "unsupported_schema_change"},
		{name: "contains assertion", before: contains, after: contains, fromComponent: text, toComponent: number, location: "contains", kind: "unsupported_schema_change"},
		{name: "narrowing with changed negated reference", before: `{"type":"number","not":` + ref + `}`, after: `{"type":"integer","not":` + ref + `}`, fromComponent: number, toComponent: text, location: "not", kind: "unsupported_schema_change"},
		{name: "unchanged negated reference", before: `{"not":` + ref + `}`, after: `{"not":` + ref + `}`, fromComponent: text, toComponent: text},
		{name: "unresolved negated reference", before: `{"not":` + ref + `}`, after: `{"not":{"$ref":"#/components/schemas/Missing"}}`, fromComponent: text, toComponent: text, location: "application/json", kind: "response_comparison_incomplete"},
		{name: "unevaluated properties", before: unevaluatedProperties, after: unevaluatedProperties, fromComponent: text, toComponent: number, location: "unevaluatedProperties", kind: "unsupported_schema_change"},
		{name: "unevaluated items", before: unevaluatedItems, after: unevaluatedItems, fromComponent: text, toComponent: number, location: "unevaluatedItems", kind: "unsupported_schema_change"},
		{name: "unevaluated properties removed", before: unevaluatedProperties, after: open, fromComponent: text, toComponent: text, location: "unevaluatedProperties", kind: "unsupported_schema_change"},
		{name: "unevaluated properties changed from a boolean", before: unevaluated, after: unevaluatedProperties, fromComponent: text, toComponent: text, kind: "unsupported_schema_change"},
		{name: "unchanged unevaluated properties", before: unevaluatedProperties, after: unevaluatedProperties, fromComponent: text, toComponent: text},
		{name: "unresolved unevaluated property schema", before: unevaluatedProperties, after: `{"type":"object","unevaluatedProperties":{"$ref":"#/components/schemas/Missing"}}`, fromComponent: text, toComponent: text, location: "application/json", kind: "response_comparison_incomplete"},
		{name: "changed dependent schema reference", before: dependent, after: dependent, fromComponent: withID, toComponent: withReference, location: "dependentSchemas", kind: "unsupported_schema_change"},
		{name: "unchanged dependent schema reference", before: dependent, after: dependent, fromComponent: withID, toComponent: withID},
		{name: "unresolved dependent schema", before: dependent, after: `{"type":"object","dependentSchemas":{"detail":{"$ref":"#/components/schemas/Missing"}}}`, fromComponent: withID, toComponent: withID, location: "application/json", kind: "response_comparison_incomplete"},
		{name: "referenced condition changes", before: conditionalIf, after: conditionalIf, fromComponent: withID, toComponent: withReference, location: "if", kind: "unsupported_schema_change"},
		{name: "referenced then branch changes", before: conditionalThen, after: conditionalThen, fromComponent: withID, toComponent: withReference, location: "then", kind: "unsupported_schema_change"},
		{name: "referenced else branch changes", before: conditionalElse, after: conditionalElse, fromComponent: withID, toComponent: withReference, location: "else", kind: "unsupported_schema_change"},
		{name: "unresolved conditional branch", before: conditionalThen, after: `{"type":"object","if":` + condition + `,"then":{"$ref":"#/components/schemas/Missing"}}`, fromComponent: withID, toComponent: withID, location: "application/json", kind: "response_comparison_incomplete"},
		{name: "conditional branch inside a union", before: `{"anyOf":[` + conditionalThen + `]}`, after: `{"anyOf":[` + conditionalThen + `]}`, fromComponent: withID, toComponent: withReference, kind: "unsupported_union_change"},
		{name: "response schema title only", before: `{"type":"string","title":"Order code"}`, after: `{"type":"string","title":"Customer order code"}`, fromComponent: text, toComponent: text},
		{name: "referenced conditional schema title only", before: conditionalThen, after: conditionalThen, fromComponent: `{"type":"string","title":"Order code"}`, toComponent: `{"type":"string","title":"Customer order code"}`},
		{name: "pattern property values", before: pattern, after: pattern, fromComponent: text, toComponent: number, location: "patternProperties", kind: "unsupported_schema_change"},
		{name: "pattern property inside a union", before: `{"anyOf":[` + pattern + `]}`, after: `{"anyOf":[` + pattern + `]}`, fromComponent: text, toComponent: number, kind: "unsupported_union_change"},
		{name: "referenced property names", before: propertyNames, after: propertyNames, fromComponent: idName, toComponent: referenceName, location: "propertyNames", kind: "unsupported_schema_change"},
		{name: "unchanged property names", before: propertyNames, after: propertyNames, fromComponent: idName, toComponent: idName},
		{name: "property names inside a union", before: `{"anyOf":[` + propertyNames + `]}`, after: `{"anyOf":[` + propertyNames + `]}`, fromComponent: idName, toComponent: referenceName, kind: "unsupported_union_change"},
		{name: "unresolved property names", before: propertyNames, after: `{"type":"object","propertyNames":{"$ref":"#/components/schemas/Missing"}}`, fromComponent: idName, toComponent: referenceName, location: "application/json", kind: "response_comparison_incomplete"},
		{name: "explicitly open object", before: open, after: explicitOpen, fromComponent: text, toComponent: text},
		{name: "always-true schema for extra fields", before: open, after: `{"type":"object","additionalProperties":{}}`, fromComponent: text, toComponent: text},
		{name: "extra properties are evaluated", before: evaluated, after: unevaluated, fromComponent: text, toComponent: text, location: "additionalProperties", kind: "unsupported_schema_change"},
		{name: "extra properties evaluated through allOf", before: `{"allOf":[` + explicitOpen + `],"unevaluatedProperties":false}`, after: `{"allOf":[` + open + `],"unevaluatedProperties":false}`, fromComponent: text, toComponent: text, kind: "unsupported_schema_change"},
		{name: "equivalent inline and referenced values", before: dictionary, after: `{"type":"object","additionalProperties":` + text + `}`, fromComponent: text, toComponent: text},
		{name: "unchanged tuple entries", before: tuple, after: tuple, fromComponent: text, toComponent: text},
		{name: "tuple order", before: `{"type":"array","prefixItems":[` + text + "," + number + `]}`, after: `{"type":"array","prefixItems":[` + number + "," + text + `]}`, fromComponent: text, toComponent: text, location: "prefixItems", kind: "unsupported_schema_change"},
		{name: "dictionary inside a union", before: nested, after: nested, fromComponent: text, toComponent: number, kind: "unsupported_union_change"},
		{name: "unresolved dictionary value", before: dictionary, after: `{"type":"object","additionalProperties":{"$ref":"#/components/schemas/Missing"}}`, fromComponent: text, toComponent: text, location: "application/json", kind: "response_comparison_incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(document(tc.before, tc.fromComponent), document(tc.after, tc.toComponent), true, &out)
			if out.BreakingCount != 0 || out.AdditionCount != 0 {
				t.Fatalf("unexpected confirmed findings: %+v", out)
			}
			if tc.kind == "" {
				if out.Status != api.ReleaseDiffContractComplete || out.UnknownCount != 0 {
					t.Fatalf("equivalent schemas produced a finding: %+v", out)
				}
			} else if out.Status != api.ReleaseDiffContractPartial || out.UnknownCount != 1 ||
				out.Unknowns[0].Location != tc.location || out.Unknowns[0].Kind != tc.kind {
				t.Fatalf("expected %s at %q: %+v", tc.kind, tc.location, out)
			}
		})
	}
}

func TestDeploymentContractNormalizesNullableByOpenAPIVersion(t *testing.T) {
	document := func(version, schema string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":%q,"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":%s}
			}}}}}}
		}`, version, schema))
	}
	const legacyNullable = `{"type":"string","nullable":true}`
	const nullableType = `{"type":["string","null"]}`
	const text = `{"type":"string"}`
	for _, tc := range []struct {
		name, fromVersion, toVersion, before, after string
		breaks                                      int
	}{
		{name: "legacy keyword has no effect in 3.1", fromVersion: "3.1.0", toVersion: "3.1.0", before: legacyNullable, after: text},
		{name: "3.0 needs a type beside nullable", fromVersion: "3.0.3", toVersion: "3.0.3", before: `{"nullable":true}`, after: `{}`},
		{name: "both versions declare nullability", fromVersion: "3.0.3", toVersion: "3.1.0", before: legacyNullable, after: nullableType},
		{name: "3.0 keyword adds nullability", fromVersion: "3.1.0", toVersion: "3.0.3", before: legacyNullable, after: legacyNullable, breaks: 1},
		{name: "3.1 type union adds nullability", fromVersion: "3.1.0", toVersion: "3.1.0", before: text, after: nullableType, breaks: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(document(tc.fromVersion, tc.before), document(tc.toVersion, tc.after), true, &out)
			if out.Status != api.ReleaseDiffContractComplete || out.AdditionCount != 0 || out.UnknownCount != 0 || out.BreakingCount != tc.breaks {
				t.Fatalf("expected %d nullability changes: %+v", tc.breaks, out)
			}
			if tc.breaks > 0 && (out.Breaking[0].Kind != "nullability_change" || out.Breaking[0].Before != false || out.Breaking[0].After != true) {
				t.Fatalf("expected added nullability: %+v", out.Breaking[0])
			}
		})
	}
}

func TestDeploymentContractReportsResponseTypeDirection(t *testing.T) {
	document := func(schema string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":%s}
			}}}}}}
		}`, schema))
	}
	const number = `{"type":"number"}`
	const integer = `{"type":"integer"}`
	const nullableInteger = `{"type":["integer","null"]}`
	const nullableText = `{"type":["string","null"]}`
	const text = `{"type":"string"}`
	for _, tc := range []struct {
		name, baseline, target, breakingKind string
		additions, unknowns                  int
	}{
		{name: "output narrows from number to integer", baseline: number, target: integer, additions: 1},
		{name: "output widens from integer to number", baseline: integer, target: number, breakingKind: "type_change"},
		{name: "conjunct keeps widened output integral", baseline: `{"type":"integer","allOf":[{"type":"integer"}]}`, target: `{"type":"number","allOf":[{"type":"integer"}]}`},
		{name: "conjunct already restricted narrowed output to integers", baseline: `{"type":"number","allOf":[{"type":"integer"}]}`, target: `{"type":"integer","allOf":[{"type":"integer"}]}`},
		{name: "alternatives can restrict a widened type", baseline: `{"type":"integer","anyOf":[{"type":"integer"}]}`, target: `{"type":"number","anyOf":[{"type":"integer"}]}`, unknowns: 1},
		{name: "numeric bounds permit only one integer", baseline: `{"type":"integer","minimum":1,"maximum":1}`, target: `{"type":"number","minimum":1,"maximum":1}`},
		{name: "numeric interval permits fractional values", baseline: `{"type":"integer","minimum":1,"maximum":2}`, target: `{"type":"number","minimum":1,"maximum":2}`, breakingKind: "type_change"},
		{name: "whole multiple excludes fractional outputs", baseline: `{"type":"integer","multipleOf":2}`, target: `{"type":"number","multipleOf":2}`},
		{name: "integer enum keeps the same outputs after widening", baseline: `{"type":"integer","enum":[1,2]}`, target: `{"type":"number","enum":[1,2]}`},
		{name: "integer enum keeps the same outputs after narrowing", baseline: `{"type":"number","enum":[1,2]}`, target: `{"type":"integer","enum":[1,2]}`},
		{name: "numeric widening admits a fractional enum value", baseline: `{"type":"integer","enum":[1,1.5]}`, target: `{"type":"number","enum":[1,1.5]}`, breakingKind: "type_change"},
		{name: "output no longer permits null", baseline: nullableText, target: text, additions: 1},
		{name: "output starts permitting null", baseline: text, target: nullableText, breakingKind: "nullability_change"},
		{name: "negation excludes newly declared null", baseline: `{"type":"string","not":{"type":"null"}}`, target: `{"type":["string","null"],"not":{"type":"null"}}`},
		{name: "negation still allows newly declared null", baseline: `{"type":"string","not":{"type":"integer"}}`, target: `{"type":["string","null"],"not":{"type":"integer"}}`, breakingKind: "nullability_change"},
		{name: "opaque composition makes declared nullability unverified", baseline: `{"type":"string","allOf":[{"type":"string"}]}`, target: `{"type":["string","null"],"allOf":[{"type":"string"}]}`, unknowns: 1},
		{name: "enum excludes the newly declared null type", baseline: `{"type":"string","enum":["ready"]}`, target: `{"type":["string","null"],"enum":["ready"]}`},
		{name: "enum already excluded the removed null type", baseline: `{"type":["string","null"],"enum":["ready"]}`, target: `{"type":"string","enum":["ready"]}`},
		{name: "nullable widening admits an enum's null value", baseline: `{"type":"string","enum":["ready",null]}`, target: `{"type":["string","null"],"enum":["ready",null]}`, breakingKind: "nullability_change"},
		{name: "items cannot change an always-empty array", baseline: `{"type":"array","maxItems":0,"items":{"type":"string"}}`, target: `{"type":"array","maxItems":0,"items":{"type":"integer"}}`},
		{name: "unreachable items need no reference resolution", baseline: `{"type":"array","maxItems":0,"items":{"$ref":"#/components/schemas/Missing"}}`, target: `{"type":"array","maxItems":0,"items":{"type":"integer"}}`},
		{name: "arrays can start emitting items when the size bound changes", baseline: `{"type":"array","maxItems":0,"items":{"type":"string"}}`, target: `{"type":"array","maxItems":1,"items":{"type":"integer"}}`, unknowns: 1},
		{name: "item types matter for nonempty arrays", baseline: `{"type":"array","maxItems":1,"items":{"type":"string"}}`, target: `{"type":"array","maxItems":1,"items":{"type":"integer"}}`, breakingKind: "type_change"},
		{name: "number type narrows but starts permitting null", baseline: number, target: nullableInteger, breakingKind: "nullability_change"},
		{name: "number type narrows while constraints change", baseline: `{"type":"number","maximum":10}`, target: `{"type":"integer","maximum":20}`, unknowns: 1},
		{name: "nullable union drops a non-null type", baseline: `{"type":["string","integer","null"]}`, target: nullableText, unknowns: 1},
		{name: "nullable union adds a non-null type", baseline: nullableText, target: `{"type":["string","integer","null"]}`, unknowns: 1},
		{name: "wider union starts permitting null", baseline: `{"type":["string","integer"]}`, target: `{"type":["string","integer","null"]}`, breakingKind: "nullability_change", unknowns: 1},
		{name: "wider union has an enum that excludes null", baseline: `{"type":["string","integer"],"enum":["only"]}`, target: `{"type":["string","integer","null"],"enum":["only"]}`, unknowns: 1},
		{name: "baseline has no declared type", baseline: `{}`, target: nullableText, unknowns: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(document(tc.baseline), document(tc.target), true, &out)
			if out.AdditionCount != tc.additions || out.UnknownCount != tc.unknowns {
				t.Fatalf("unexpected output classification: %+v", out)
			}
			if tc.breakingKind == "" {
				if out.BreakingCount != 0 {
					t.Fatalf("narrowing should produce no breaking findings: %+v", out)
				}
			} else if out.BreakingCount != 1 || out.Breaking[0].Kind != tc.breakingKind {
				t.Fatalf("expected one %s breaking finding: %+v", tc.breakingKind, out)
			} else if tc.breakingKind == "nullability_change" && (out.Breaking[0].Before != false || out.Breaking[0].After != true) {
				t.Fatalf("expected newly permitted null values: %+v", out.Breaking[0])
			}
			if tc.additions == 1 && out.Additions[0].Kind != "response_schema_narrowed" {
				t.Fatalf("expected a compatible narrowing: %+v", out.Additions)
			}
		})
	}
}

func TestDeploymentContractSnapshotNarrowingKeepsPromotionBehavior(t *testing.T) {
	snapshot := func(schema string) (*Spec, []byte) {
		t.Helper()
		spec, err := LoadBytes([]byte(fmt.Sprintf(`{
			"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":%s}
			}}}}}}
		}`, schema)))
		if err != nil {
			t.Fatal(err)
		}
		raw, _, err := MarshalSnapshot(spec)
		if err != nil {
			t.Fatal(err)
		}
		captured, err := UnmarshalSnapshot(raw)
		if err != nil {
			t.Fatal(err)
		}
		return captured, raw
	}
	base, baseRaw := snapshot(`{"type":"number"}`)
	target, targetRaw := snapshot(`{"type":"integer"}`)
	var out api.ReleaseDiffAPIContract
	CompareDeploymentContracts(base, target, false, &out)
	if out.Status != api.ReleaseDiffContractPartial || out.BreakingCount != 0 || out.AdditionCount != 0 {
		t.Fatalf("snapshot evidence should not overstate response compatibility: %+v", out)
	}
	gate, err := CompareSnapshots(baseRaw, targetRaw)
	if err != nil || !gate.Blocking() || len(gate.Breaks) != 1 || gate.Breaks[0].Kind != SchemaKindTypeChange {
		t.Fatalf("historical promotion checks should retain their type-change policy: %+v, %v", gate, err)
	}

	base, _ = snapshot(`{"type":"string","items":{"type":"string"}}`)
	target, _ = snapshot(`{"type":"string","items":{"type":"integer"}}`)
	out = api.ReleaseDiffAPIContract{RequestStatus: api.ReleaseDiffContractUnavailable}
	CompareDeploymentContracts(base, target, false, &out)
	if out.Status != api.ReleaseDiffContractPartial || out.BreakingCount+out.AdditionCount+out.UnknownCount != 0 {
		t.Fatalf("array keywords cannot change a retained string response schema: %+v", out)
	}
	for _, tc := range []struct {
		name, before, after, location string
		breaks, unknowns              int
	}{
		{name: "enum may constrain declared type", before: `{"type":"integer","enum":[1,2]}`, after: `{"type":"number","enum":[1,2]}`, location: "type", unknowns: 1},
		{name: "enum may constrain nullability", before: `{"type":"string","enum":["ready"]}`, after: `{"type":["string","null"],"enum":["ready"]}`, location: "type", unknowns: 1},
		{name: "array limit may prevent any items", before: `{"type":"array","maxItems":0,"items":{"type":"string"}}`, after: `{"type":"array","maxItems":0,"items":{"type":"integer"}}`, location: "items", unknowns: 1},
		{name: "concrete type widening", before: `{"type":"integer"}`, after: `{"type":"number"}`, breaks: 1},
		{name: "concrete item type change", before: `{"type":"array","items":{"type":"string"}}`, after: `{"type":"array","items":{"type":"integer"}}`, breaks: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base, _ := snapshot(tc.before)
			target, _ := snapshot(tc.after)
			out := api.ReleaseDiffAPIContract{RequestStatus: api.ReleaseDiffContractUnavailable}
			CompareDeploymentContracts(base, target, false, &out)
			if out.Status != api.ReleaseDiffContractPartial || out.BreakingCount != tc.breaks || out.UnknownCount != tc.unknowns ||
				(tc.unknowns > 0 && out.Unknowns[0].Location != tc.location) {
				t.Fatalf("unexpected snapshot comparison: %+v", out)
			}
		})
	}
}

func TestDeploymentContractComparesEffectiveDialects(t *testing.T) {
	document := func(docDialect, schema string) *Spec {
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0",%s"paths":{"/orders":{"get":{"responses":{"200":{"description":"ok","content":{
				"application/json":{"schema":%s}
			}}}}}}
		}`, docDialect, schema))
	}
	const text = `{"type":"string"}`
	const explicitDefault = `{"type":"string","$schema":"https://spec.openapis.org/oas/3.1/dialect/base#"}`
	const explicit2020 = `{"type":"string","$schema":"https://json-schema.org/draft/2020-12/schema"}`
	const defaultDocument = `"jsonSchemaDialect":"https://spec.openapis.org/oas/3.1/dialect/base",`
	const draft2020Document = `"jsonSchemaDialect":"https://json-schema.org/draft/2020-12/schema",`
	for _, tc := range []struct {
		name, fromDialect, toDialect, fromSchema, toSchema, unknown string
	}{
		{name: "explicit OpenAPI default schema dialect", fromSchema: text, toSchema: explicitDefault},
		{name: "explicit document default", fromSchema: text, toSchema: text, toDialect: defaultDocument},
		{name: "explicit inherited JSON Schema dialect", fromDialect: draft2020Document, toDialect: draft2020Document, fromSchema: text, toSchema: explicit2020},
		{name: "different effective dialect", fromSchema: text, toSchema: explicit2020, unknown: "unsupported_schema_change"},
		{name: "different inherited dialect", fromSchema: text, toSchema: text, toDialect: draft2020Document, unknown: "unsupported_schema_change"},
		{name: "unknown schema dialect", fromSchema: text, toSchema: `{"type":"string","$schema":"https://example.com/dialect"}`, unknown: "response_comparison_incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(document(tc.fromDialect, tc.fromSchema), document(tc.toDialect, tc.toSchema), true, &out)
			if out.BreakingCount != 0 || out.AdditionCount != 0 {
				t.Fatalf("unexpected confirmed findings: %+v", out)
			}
			if tc.unknown == "" {
				if out.Status != api.ReleaseDiffContractComplete || out.UnknownCount != 0 {
					t.Fatalf("equivalent dialect declarations should compare cleanly: %+v", out)
				}
			} else if out.Status != api.ReleaseDiffContractPartial || out.UnknownCount != 1 || out.Unknowns[0].Kind != tc.unknown {
				t.Fatalf("expected %s when dialects differ: %+v", tc.unknown, out)
			}
		})
	}
}

func TestDeploymentContractCapsDetailsAndKeepsDeterministicCounts(t *testing.T) {
	paths := make([]string, 0, api.ReleaseDiffContractFindingsMax+3)
	for i := api.ReleaseDiffContractFindingsMax + 2; i >= 0; i-- {
		paths = append(paths, fmt.Sprintf(`"/operation-%03d":{"get":{"responses":{"204":{"description":"ok"}}}}`, i))
	}
	base := deploymentContractFixture(t, `{"openapi":"3.1.0","paths":{`+strings.Join(paths, ",")+`}}`)
	target := deploymentContractFixture(t, `{"openapi":"3.1.0","paths":{}}`)
	var out api.ReleaseDiffAPIContract
	CompareDeploymentContracts(base, target, true, &out)
	if !out.Truncated || len(out.Breaking) != api.ReleaseDiffContractFindingsMax || out.BreakingCount != len(paths) || out.Breaking[0].Path != "/operation-000" {
		t.Fatalf("incorrect cap or counts: %d/%d, truncated=%v", len(out.Breaking), out.BreakingCount, out.Truncated)
	}
}

func deploymentContractFixture(t *testing.T, document string) *Spec {
	t.Helper()
	spec, err := LoadDeploymentContract([]byte(document))
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestDeploymentContractResponseObjectConjunction(t *testing.T) {
	const flat = `{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}`
	const composed = `{"type":"object","allOf":[{"type":"object","required":["id"]},{"allOf":[{"properties":{"id":{"type":"string"}}}]}]}`
	const opaque = `{"type":"object","allOf":[{"required":["id"],"properties":{"id":{"type":"string"}}},{"properties":{"id":{"minLength":1}}}]}`
	doc := func(t *testing.T, schema string) *Spec {
		t.Helper()
		return deploymentContractFixture(t, fmt.Sprintf(
			`{"openapi":"3.1.0","paths":{"/items":{"get":{"responses":{"200":{"content":{"application/json":{"schema":%s}}}}}}}}`, schema))
	}
	for _, test := range []struct {
		name, baseline, target string
		breaks                 int
		status                 string
	}{
		{name: "equivalent conjunction", baseline: flat, target: composed, status: api.ReleaseDiffContractComplete},
		{name: "equivalent reverse", baseline: composed, target: flat, status: api.ReleaseDiffContractComplete},
		{name: "actual removal from composed baseline", baseline: composed, target: `{"type":"object"}`, breaks: 1, status: api.ReleaseDiffContractComplete},
		{name: "overlapping constraints need review", baseline: flat, target: opaque, status: api.ReleaseDiffContractPartial},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(doc(t, test.baseline), doc(t, test.target), true, &out)
			if out.Status != test.status || out.BreakingCount != test.breaks || out.AdditionCount != 0 {
				t.Fatalf("unexpected response contract findings: %+v", out)
			}
			if test.breaks != 0 && (out.Breaking[0].Kind != "field_removed" || out.Breaking[0].Location != "properties.id") {
				t.Fatalf("did not identify the removed property: %+v", out.Breaking)
			}
		})
	}
}

func TestDeploymentContractChecksRequiredResponseHeaders(t *testing.T) {
	const required = `{"Location":{"required":true,"schema":{"type":"string"}}}`
	const optional = `{"Location":{"schema":{"type":"string"}}}`
	doc := func(t *testing.T, status, headers string) *Spec {
		t.Helper()
		return deploymentContractFixture(t, fmt.Sprintf(`{"openapi":"3.1.0",
			"components":{"headers":{"LinkLocation":{"required":true,"schema":{"type":"string"}}}},
			"paths":{"/items":{"post":{"responses":{"%s":{"description":"Created","headers":%s}}}}}}`, status, headers))
	}
	for _, test := range []struct {
		name, before, after, finding string
		breaking                     bool
	}{
		{name: "removal", before: required, after: "{}", finding: "response_header_removed", breaking: true},
		{name: "required guarantee weakened", before: required, after: optional, finding: "response_header_required_removed", breaking: true},
		{name: "referenced header removed", before: `{"Location":{"$ref":"#/components/headers/LinkLocation"}}`, after: "{}", finding: "response_header_removed", breaking: true},
		{name: "optional removal needs review", before: optional, after: "{}", finding: "response_header_changed"},
		{name: "case and description are immaterial", before: required, after: `{"location":{"required":true,"description":"Target","schema":{"type":"string"}},"Content-Type":{"required":true}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(doc(t, "201", test.before), doc(t, "201", test.after), true, &out)
			if test.finding == "" {
				if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount+out.AdditionCount+out.UnknownCount != 0 {
					t.Fatalf("equivalent response headers reported a difference: %+v", out)
				}
				return
			}
			findings := out.Unknowns
			if test.breaking {
				findings = out.Breaking
			}
			if len(findings) != 1 || findings[0].Kind != test.finding || findings[0].ResponseStatus != "201" || findings[0].Location != "/headers/location" {
				t.Fatalf("unexpected response header findings: %+v", out)
			}
		})
	}
	t.Run("status fallback retains the guarantee", func(t *testing.T) {
		var out api.ReleaseDiffAPIContract
		CompareDeploymentContracts(doc(t, "201", required), doc(t, "2XX", required), true, &out)
		if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount != 0 || out.UnknownCount != 0 {
			t.Fatalf("fallback should retain the header guarantee: %+v", out)
		}
	})
}

func TestDeploymentContractResolvesResponseHeaderSchemas(t *testing.T) {
	const local = `{"$ref":"#/components/schemas/Quota"}`
	const renamed = `{"$ref":"#/components/schemas/RenamedQuota"}`
	const external = `{"$ref":"https://example.com/headers.yaml#/Quota"}`
	document := func(t *testing.T, header, quotaType string) *Spec {
		t.Helper()
		return deploymentContractFixture(t, fmt.Sprintf(`{
			"openapi":"3.1.0",
			"components":{"schemas":{"Quota":{"type":%[1]q},"RenamedQuota":{"type":%[1]q}}},
			"paths":{"/orders":{"get":{"responses":{"200":{"description":"OK","headers":{"X-Quota":%[2]s}}}}}}
		}`, quotaType, header))
	}
	schema := func(raw string) string { return `{"required":true,"schema":` + raw + `}` }
	content := func(raw string) string {
		return `{"required":true,"content":{"application/json":{"schema":` + raw + `}}}`
	}
	for _, test := range []struct {
		name, before, after, targetType, finding string
		breaking                                 bool
	}{
		{name: "unchanged reference", before: schema(local), after: schema(local), targetType: "integer"},
		{name: "equivalent renamed reference", before: schema(local), after: schema(renamed), targetType: "integer"},
		{name: "changed referenced type", before: schema(local), after: schema(local), targetType: "string",
			finding: "response_header_schema_breaking", breaking: true},
		{name: "changed referenced content type schema", before: content(local), after: content(local), targetType: "string",
			finding: "response_header_schema_breaking", breaking: true},
		{name: "external reference unresolved", before: schema(external), after: schema(external), targetType: "integer",
			finding: "response_header_comparison_incomplete"},
		{name: "missing nested reference", before: schema(local), after: schema(`{"type":"array","items":{"$ref":"#/components/schemas/Missing"}}`), targetType: "integer",
			finding: "response_header_comparison_incomplete"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out api.ReleaseDiffAPIContract
			CompareDeploymentContracts(document(t, test.before, "integer"), document(t, test.after, test.targetType), true, &out)
			if test.finding == "" {
				if out.Status != api.ReleaseDiffContractComplete || out.BreakingCount+out.UnknownCount+out.AdditionCount != 0 {
					t.Fatalf("equivalent schemas reported a change: %+v", out)
				}
				return
			}
			findings := out.Unknowns
			if test.breaking {
				findings = out.Breaking
			} else if out.Status != api.ReleaseDiffContractPartial || out.BreakingCount != 0 {
				t.Fatalf("unresolved schema should produce partial evidence: %+v", out)
			}
			if len(findings) != 1 || findings[0].Kind != test.finding || findings[0].Location != "/headers/x-quota" {
				t.Fatalf("expected %s at the header: %+v", test.finding, out)
			}
		})
	}
}
