package openapidiff

import (
	"maps"
	"reflect"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/net/http/httpguts"
)

func compareReleaseResponseHeaders(base, target *Spec, before, after *Response, work *requestWork, finding api.ReleaseDiffContractFinding, out *api.ReleaseDiffAPIContract) {
	// The response comparison already reports unresolved response objects.
	if before.Raw == nil || after.Raw == nil || before.Raw["$ref"] != nil || after.Raw["$ref"] != nil {
		return
	}
	baseline, baselineKnown := releaseResponseHeaders(base, before, work)
	proposed, proposedKnown := releaseResponseHeaders(target, after, work)
	if !baselineKnown || !proposedKnown {
		finding.Kind, finding.Location = "response_header_comparison_incomplete", "/headers"
		out.Unknowns = append(out.Unknowns, finding)
		return
	}
	for _, name := range unionSortedKeys(baseline, proposed) {
		left, right := baseline[name], proposed[name]
		if reflect.DeepEqual(left, right) {
			continue
		}
		change := finding
		change.Location = "/headers/" + requestPointer(name)
		wasRequired, _ := left["required"].(bool)
		isRequired, _ := right["required"].(bool)
		switch {
		case wasRequired && right == nil:
			change.Kind = "response_header_removed"
			out.Breaking = append(out.Breaking, change)
		case wasRequired && !isRequired:
			change.Kind, change.Before, change.After = "response_header_required_removed", true, false
			out.Breaking = append(out.Breaking, change)
		default:
			change.Kind = "response_header_changed"
			out.Unknowns = append(out.Unknowns, change)
		}
	}
}

func releaseResponseHeaders(spec *Spec, response *Response, work *requestWork) (map[string]map[string]any, bool) {
	raw, present := response.Raw["headers"]
	if !present {
		return nil, true
	}
	headers, valid := raw.(map[string]any)
	if !valid || !work.use(len(headers)) {
		return nil, false
	}
	parser := requestParser{spec: spec, work: work, row: &RequestRoute{}}
	normalized := make(map[string]map[string]any, len(headers))
	for _, name := range requestSortedKeys(headers) {
		// OpenAPI ignores Content-Type in the response header map.
		if strings.EqualFold(name, "Content-Type") {
			continue
		}
		if !httpguts.ValidHeaderFieldName(name) || !work.metadata(name) {
			return nil, false
		}
		canonical := strings.ToLower(name)
		if normalized[canonical] != nil {
			return nil, false
		}
		location := "/headers/" + requestPointer(canonical)
		rawHeader, resolved := parser.resolve(headers[name], "headers", location, 0, map[string]bool{})
		header, valid := rawHeader.(map[string]any)
		if !resolved || !valid {
			return nil, false
		}
		required, valid := parser.boolean(header, "required", false, location+"/required")
		if !valid {
			return nil, false
		}
		shape := maps.Clone(header)
		delete(shape, "description")
		delete(shape, "example")
		delete(shape, "examples")
		if !required {
			delete(shape, "required")
		}
		normalized[canonical] = shape
	}
	return normalized, true
}
