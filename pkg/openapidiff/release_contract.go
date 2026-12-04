package openapidiff

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// LoadDeploymentContract accepts only documents that identify their HTTP
// operations. An unresolved path item cannot establish an operation removal.
func LoadDeploymentContract(raw []byte) (*Spec, error) {
	spec, err := LoadBytes(raw)
	if err != nil {
		return nil, err
	}
	version := spec.OpenAPIVersion()
	if _, ok := spec.Raw["paths"].(map[string]any); !ok ||
		(!strings.HasPrefix(version, "3.0.") && !strings.HasPrefix(version, "3.1.")) {
		return nil, errors.New("unsupported deployment contract")
	}
	for path, item := range spec.Paths {
		if !strings.HasPrefix(path, "/") || !requestMetadata(path) {
			return nil, errors.New("invalid deployment contract path")
		}
		if _, referenced := item.Raw["$ref"]; referenced {
			return nil, errors.New("unresolved deployment contract path item")
		}
		for _, method := range pathItemMethods {
			if _, declared := item.Raw[method]; declared && item.Methods[method] == nil {
				return nil, errors.New("unparsed deployment contract operation")
			}
		}
	}
	return spec, nil
}

// CompareDeploymentContracts reuses the structural response differ and the
// request classifier. Captured response snapshots have no raw request inputs.
func CompareDeploymentContracts(base, target *Spec, hasDocuments bool, out *api.ReleaseDiffAPIContract) {
	left, right := releaseResponseViews(base, target, hasDocuments, &out.Unknowns)
	responses := CompareDetailed(left, right)
	breakingFields := make(map[[4]string]bool, len(responses.Breaks))
	for _, b := range responses.Breaks {
		kind := string(b.Kind)
		if b.Kind == SchemaKindFieldRemoved && b.PathInSchema == "" {
			kind = "response_removed"
			if b.Status == "" {
				kind = "operation_removed"
			}
		}
		out.Breaking = append(out.Breaking, api.ReleaseDiffContractFinding{
			Kind: kind, Path: b.Path, Method: strings.ToUpper(b.Method), ResponseStatus: b.Status,
			Location: b.PathInSchema, Before: b.Before, After: b.After,
		})
		breakingFields[[4]string{b.Path, b.Method, b.Status, b.PathInSchema}] = true
	}
	for _, a := range CompareAdditive(left, right) {
		if a.PathInSchema != "" && breakingFields[[4]string{a.Path, a.Method, a.Status, a.PathInSchema}] {
			continue
		}
		out.Additions = append(out.Additions, api.ReleaseDiffContractFinding{
			Kind: string(a.Kind), Path: a.Path, Method: strings.ToUpper(a.Method), ResponseStatus: a.Status,
			Location: a.PathInSchema,
		})
	}
	for _, u := range responses.Unknowns {
		out.Unknowns = append(out.Unknowns, api.ReleaseDiffContractFinding{
			Kind: string(u.Code), Path: u.Path, Method: strings.ToUpper(u.Method), ResponseStatus: u.Status, Location: u.PathInSchema,
		})
	}
	if hasDocuments {
		compareReleaseRequests(base, target, out)
	}
	for _, group := range []*[]api.ReleaseDiffContractFinding{&out.Breaking, &out.Additions} {
		*group = slices.DeleteFunc(*group, func(f api.ReleaseDiffContractFinding) bool {
			if releaseFindingSafe(f) {
				return false
			}
			out.Unknowns = append(out.Unknowns, api.ReleaseDiffContractFinding{Kind: "metadata_limit"})
			return true
		})
	}
	for i, finding := range out.Unknowns {
		if !releaseFindingSafe(finding) {
			out.Unknowns[i] = api.ReleaseDiffContractFinding{Kind: "metadata_limit"}
		}
	}
	if out.RequestStatus == api.ReleaseDiffContractComplete && len(out.Unknowns) == 0 {
		out.Status = api.ReleaseDiffContractComplete
	} else {
		out.Status = api.ReleaseDiffContractPartial
	}
	out.Breaking, out.BreakingCount = limitReleaseFindings(out.Breaking)
	out.Additions, out.AdditionCount = limitReleaseFindings(out.Additions)
	out.Unknowns, out.UnknownCount = limitReleaseFindings(out.Unknowns)
	out.Truncated = out.BreakingCount > len(out.Breaking) || out.AdditionCount > len(out.Additions) || out.UnknownCount > len(out.Unknowns)
}

func compareReleaseRequests(base, target *Spec, out *api.ReleaseDiffAPIContract) {
	out.RequestStatus = api.ReleaseDiffContractComplete
	requests, err := CompareRequests(base, target)
	if err != nil {
		out.RequestStatus = api.ReleaseDiffContractPartial
		out.Unknowns = append(out.Unknowns, api.ReleaseDiffContractFinding{Kind: "request_comparison_incomplete"})
		return
	}
	for _, route := range requests.Routes {
		if route.Changed && route.Complete && route.Status == "no_supported_breaks" {
			out.Additions = append(out.Additions, api.ReleaseDiffContractFinding{
				Kind: "compatible_request_change", Path: route.Path, Method: route.Method,
			})
		}
		for _, row := range route.Findings {
			change := api.ReleaseDiffContractFinding{Kind: row.Code, Path: route.Path, Method: route.Method, Location: row.Location}
			if row.Severity == "breaking" {
				switch row.Code {
				case "parameter_required", "request_body_required", "property_required":
					change.Before, change.After = false, true
				}
				out.Breaking = append(out.Breaking, change)
				continue
			}
			switch row.Revision {
			case "base":
				change.Side = "baseline"
			case "candidate":
				change.Side = "target"
			}
			out.RequestStatus = api.ReleaseDiffContractPartial
			out.Unknowns = append(out.Unknowns, change)
		}
	}
}

// Release history must keep operation changes visible even when a particular
// response cannot be interpreted. Mask shared responses with incomplete or
// excessively complex evidence on both sides before using the existing differ.
func releaseResponseViews(base, target *Spec, hasDocuments bool, unknown *[]api.ReleaseDiffContractFinding) (*Spec, *Spec) {
	left, right := base.copyMaps(), target.copyMaps()
	budget := api.RequestCompatibilityMaxNodes
	for _, path := range unionSortedKeys(left.Paths, right.Paths) {
		before, after := left.Paths[path], right.Paths[path]
		if before == nil || after == nil {
			continue
		}
		for _, method := range unionSortedKeys(before.Methods, after.Methods) {
			a, b := before.Methods[method], after.Methods[method]
			if a == nil || b == nil {
				continue
			}
			cloneA, cloneB := *a, *b
			if invalidReleaseResponses(a) || invalidReleaseResponses(b) {
				cloneA.Responses, cloneB.Responses = nil, nil
				*unknown = append(*unknown, api.ReleaseDiffContractFinding{Kind: "response_comparison_incomplete", Path: path, Method: strings.ToUpper(method)})
			} else {
				cloneA.Responses, cloneB.Responses = maps.Clone(a.Responses), maps.Clone(b.Responses)
				for _, status := range unionSortedKeys(a.Responses, b.Responses) {
					if strings.HasPrefix(status, "x-") {
						delete(cloneA.Responses, status)
						delete(cloneB.Responses, status)
						continue
					}
					ra, rb := a.Responses[status], b.Responses[status]
					if ra == nil || rb == nil {
						continue
					}
					if !releaseResponseReady(base, ra, hasDocuments, &budget) || !releaseResponseReady(target, rb, hasDocuments, &budget) {
						delete(cloneA.Responses, status)
						delete(cloneB.Responses, status)
						*unknown = append(*unknown, api.ReleaseDiffContractFinding{Kind: "response_comparison_incomplete", Path: path, Method: strings.ToUpper(method), ResponseStatus: status})
					}
				}
			}
			before.Methods[method], after.Methods[method] = &cloneA, &cloneB
		}
	}
	return left, right
}

func invalidReleaseResponses(op *Operation) bool {
	value, present := op.Raw["responses"]
	_, object := value.(map[string]any)
	return present && !object
}

func releaseResponseReady(spec *Spec, response *Response, hasDocuments bool, budget *int) bool {
	if _, referenced := response.Raw["$ref"]; referenced || (hasDocuments && response.Raw == nil) {
		return false
	}
	if data, declared := response.Raw["content"]; declared {
		content, ok := data.(map[string]any)
		if !ok {
			return false
		}
		for media, value := range content {
			schemaContainer, ok := value.(map[string]any)
			_, schemaDeclared := schemaContainer["schema"]
			if !ok || (schemaDeclared && response.Content[media] == nil) {
				return false
			}
		}
	}
	for _, media := range requestSortedKeys(response.Content) {
		if !releaseResponseSchemaReady(spec, response.Content[media], 0, budget) {
			return false
		}
	}
	return true
}

func releaseResponseSchemaReady(spec *Spec, schema *Schema, depth int, budget *int) bool {
	if schema == nil {
		return true
	}
	resolved := schema
	for hops := 0; resolved.Ref != ""; hops++ {
		name, local := strings.CutPrefix(resolved.Ref, "#/components/schemas/")
		if !local || hops >= 8 || spec.Components[name] == nil {
			return false
		}
		resolved = spec.Components[name]
	}
	*budget -= 1 + len(resolved.Properties) + len(resolved.Required) + len(resolved.OneOf)*len(resolved.OneOf) + len(resolved.AnyOf)*len(resolved.AnyOf)
	if *budget < 0 || depth >= 8 {
		return false
	}
	for _, name := range requestSortedKeys(resolved.Properties) {
		if !releaseResponseSchemaReady(spec, resolved.Properties[name], depth+1, budget) {
			return false
		}
	}
	for _, alternatives := range [][]*Schema{resolved.OneOf, resolved.AnyOf} {
		for _, child := range alternatives {
			if !releaseResponseSchemaReady(spec, child, depth+1, budget) {
				return false
			}
		}
	}
	return releaseResponseSchemaReady(spec, resolved.Items, depth+1, budget)
}

func releaseFindingSafe(f api.ReleaseDiffContractFinding) bool {
	if !requestMetadata(f.Path) || !requestMetadata(f.Method) || !requestMetadata(f.ResponseStatus) || !requestMetadata(f.Location) {
		return false
	}
	for _, v := range []any{f.Before, f.After} {
		if value, ok := v.(string); ok && !requestMetadata(value) {
			return false
		}
	}
	return true
}

func limitReleaseFindings(findings []api.ReleaseDiffContractFinding) ([]api.ReleaseDiffContractFinding, int) {
	compare := func(a, b api.ReleaseDiffContractFinding) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Method, b.Method), strings.Compare(a.ResponseStatus, b.ResponseStatus),
			strings.Compare(a.Location, b.Location), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Side, b.Side))
	}
	slices.SortStableFunc(findings, compare)
	count := len(findings)
	return findings[:min(count, api.ReleaseDiffContractFindingsMax)], count
}
