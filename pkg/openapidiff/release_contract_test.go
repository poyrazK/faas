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
		{Kind: "type_change", Method: "POST", Path: "/orders", ResponseStatus: "200", Location: "properties.id", Before: "string", After: "integer"},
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
