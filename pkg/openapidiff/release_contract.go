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
	spec, err := loadBytes(raw, releaseSchemaProjection)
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
	base, renames := alignReleaseContractPaths(base, target)
	left, right := releaseResponseViews(base, target, hasDocuments, out)
	responses := compareDetailed(left, right, true)
	nonAdditiveFields := make(map[[5]string]bool, len(responses.Breaks))
	for _, u := range responses.Unknowns {
		if u.Code == SchemaUnknownResponsePropertyAddition {
			nonAdditiveFields[[5]string{u.Path, u.Method, u.Status, u.MediaType, u.PathInSchema}] = true
		}
	}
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
			MediaType: b.MediaType, Location: b.PathInSchema, Before: b.Before, After: b.After,
		})
		nonAdditiveFields[[5]string{b.Path, b.Method, b.Status, b.MediaType, b.PathInSchema}] = true
	}
	for _, a := range append(compareAdditive(left, right, true), responses.narrowings...) {
		if a.PathInSchema != "" && nonAdditiveFields[[5]string{a.Path, a.Method, a.Status, a.MediaType, a.PathInSchema}] {
			continue
		}
		out.Additions = append(out.Additions, api.ReleaseDiffContractFinding{
			Kind: string(a.Kind), Path: a.Path, Method: strings.ToUpper(a.Method), ResponseStatus: a.Status,
			MediaType: a.MediaType, Location: a.PathInSchema,
		})
	}
	for _, u := range responses.Unknowns {
		out.Unknowns = append(out.Unknowns, api.ReleaseDiffContractFinding{
			Kind: string(u.Code), Path: u.Path, Method: strings.ToUpper(u.Method), ResponseStatus: u.Status, MediaType: u.MediaType, Location: u.PathInSchema,
		})
	}
	if hasDocuments {
		compareReleaseRequests(base, target, renames, out)
		compareReleaseSecurity(base, target, out)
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

func compareReleaseRequests(base, target *Spec, renames map[string]map[string]string, out *api.ReleaseDiffAPIContract) {
	out.RequestStatus = api.ReleaseDiffContractComplete
	requests, err := compareRequests(base, target, renames)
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
			change := releaseRequestFinding(route.Path, route.Method, row)
			if row.Severity == "breaking" {
				switch row.Code {
				case "parameter_required", "request_body_required", "property_required":
					change.Before, change.After = false, true
				}
				out.Breaking = append(out.Breaking, change)
				continue
			}
			out.RequestStatus = api.ReleaseDiffContractPartial
			out.Unknowns = append(out.Unknowns, change)
		}
	}
}

func compareReleaseSecurity(base, target *Spec, out *api.ReleaseDiffAPIContract) {
	security, err := CompareSecurity(base, target)
	if err != nil {
		out.RequestStatus = api.ReleaseDiffContractPartial
		out.Unknowns = append(out.Unknowns, api.ReleaseDiffContractFinding{Kind: "security_comparison_incomplete", Location: "/security"})
		return
	}
	for _, route := range security.Routes {
		for _, row := range route.Findings {
			change := releaseRequestFinding(route.Path, route.Method, row)
			if row.Severity == "client_breaking" {
				out.Breaking = append(out.Breaking, change)
				continue
			}
			out.RequestStatus = api.ReleaseDiffContractPartial
			out.Unknowns = append(out.Unknowns, change)
		}
	}
}

func releaseRequestFinding(path, method string, row RequestFinding) api.ReleaseDiffContractFinding {
	change := api.ReleaseDiffContractFinding{Kind: row.Code, Path: path, Method: method, Location: row.Location}
	switch row.Revision {
	case "base":
		change.Side = "baseline"
	case "candidate":
		change.Side = "target"
	}
	return change
}

// Align template renames without rewriting raw parameter references or the
// source specs. A literal path match takes precedence over a template match.
func alignReleaseContractPaths(base, target *Spec) (*Spec, map[string]map[string]string) {
	baselineTemplates := releaseContractPathTemplates(base)
	targetTemplates := releaseContractPathTemplates(target)
	aligned := base
	var renames map[string]map[string]string
	for shape, old := range baselineTemplates {
		next := targetTemplates[shape]
		if len(old) != 1 || len(next) != 1 || base.Paths[next[0].path] != nil || target.Paths[old[0].path] != nil {
			continue
		}
		if aligned == base {
			copy := *base
			copy.Paths = maps.Clone(base.Paths)
			aligned = &copy
			renames = make(map[string]map[string]string)
		}
		aligned.Paths[next[0].path] = base.Paths[old[0].path]
		delete(aligned.Paths, old[0].path)
		parameters := make(map[string]string, len(old[0].parameters))
		for i, name := range old[0].parameters {
			parameters[name] = next[0].parameters[i]
		}
		renames[next[0].path] = parameters
	}
	return aligned, renames
}

type releaseContractPath struct {
	path       string
	parameters []string
}

func releaseContractPathTemplates(spec *Spec) map[string][]releaseContractPath {
	templates := make(map[string][]releaseContractPath)
	for path := range spec.Paths {
		shape, parameters := releaseContractPathShape(path)
		if len(parameters) != 0 {
			templates[shape] = append(templates[shape], releaseContractPath{path: path, parameters: parameters})
		}
	}
	return templates
}

func releaseContractPathShape(path string) (string, []string) {
	var shape strings.Builder
	var parameters []string
	for {
		literal, rest, templated := strings.Cut(path, "{")
		if strings.Contains(literal, "}") {
			return "", nil
		}
		shape.WriteString(literal)
		if !templated {
			return shape.String(), parameters
		}
		name, tail, closed := strings.Cut(rest, "}")
		if !closed || name == "" || strings.Contains(name, "{") || slices.Contains(parameters, name) {
			return "", nil
		}
		parameters = append(parameters, name)
		shape.WriteString("{}")
		path = tail
	}
}

// Project the effective response for each comparison group before running
// the structural differ. Keep operation changes visible when a response
// cannot be interpreted.
func releaseResponseViews(base, target *Spec, hasDocuments bool, out *api.ReleaseDiffAPIContract) (*Spec, *Spec) {
	left, right := base.copyMaps(), target.copyMaps()
	budget := api.RequestCompatibilityMaxNodes
	headerWork := &requestWork{}
	for _, path := range unionSortedKeys(left.Paths, right.Paths) {
		if strings.HasPrefix(path, "x-") {
			delete(left.Paths, path)
			delete(right.Paths, path)
			continue
		}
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
			if invalidDeclaredResponses(a) || invalidDeclaredResponses(b) {
				cloneA.Responses, cloneB.Responses = nil, nil
				out.Unknowns = append(out.Unknowns, api.ReleaseDiffContractFinding{Kind: "response_comparison_incomplete", Path: path, Method: strings.ToUpper(method)})
			} else {
				statuses := releaseResponseStatuses(a.Responses, b.Responses)
				cloneA.Responses = make(map[string]*Response, len(statuses))
				cloneB.Responses = make(map[string]*Response, len(statuses))
				for _, status := range statuses {
					ra, rb := effectiveReleaseResponse(a.Responses, status), effectiveReleaseResponse(b.Responses, status)
					if ra != nil && rb != nil {
						if hasDocuments {
							finding := api.ReleaseDiffContractFinding{Path: path, Method: strings.ToUpper(method), ResponseStatus: status}
							compareReleaseResponseHeaders(base, target, ra, rb, headerWork, finding, out)
						}
						var unverified []string
						ra, rb, unverified = releaseResponsePair(base, target, ra, rb, hasDocuments, &budget)
						for _, media := range unverified {
							out.Unknowns = append(out.Unknowns, api.ReleaseDiffContractFinding{
								Kind: "response_comparison_incomplete", Path: path, Method: strings.ToUpper(method), ResponseStatus: status, MediaType: media, Location: media,
							})
						}
					}
					if ra != nil {
						cloneA.Responses[status] = ra
					}
					if rb != nil {
						cloneB.Responses[status] = rb
					}
				}
			}
			before.Methods[method], after.Methods[method] = &cloneA, &cloneB
		}
	}
	return left, right
}

// Split both contracts at their declared exact codes and ranges. A range
// covers the rest of its class, and default covers the remaining classes.
func releaseResponseStatuses(baseline, target map[string]*Response) []string {
	keys := unionSortedKeys(baseline, target)
	var exact [5]int
	var ranges [5]bool
	for _, status := range keys {
		class := releaseResponseClass(status)
		if class < 0 {
			continue
		}
		if status[1:] == "XX" {
			ranges[class] = true
		} else {
			exact[class]++
		}
	}
	defaultUsed := false
	for class, count := range exact {
		if !ranges[class] && count < 100 {
			defaultUsed = true
			break
		}
	}
	return slices.DeleteFunc(keys, func(status string) bool {
		if status == "default" {
			return !defaultUsed
		}
		if class := releaseResponseClass(status); class >= 0 && status[1:] == "XX" {
			return exact[class] == 100
		}
		return strings.HasPrefix(status, "x-")
	})
}

func effectiveReleaseResponse(responses map[string]*Response, status string) *Response {
	if response := responses[status]; response != nil {
		return response
	}
	if releaseResponseClass(status) < 0 {
		return nil
	}
	if response := responses[status[:1]+"XX"]; response != nil {
		return response
	}
	return responses["default"]
}

func releaseResponseClass(status string) int {
	if len(status) != 3 || status[0] < '1' || status[0] > '5' {
		return -1
	}
	if status[1:] != "XX" && (status[1] < '0' || status[1] > '9' || status[2] < '0' || status[2] > '9') {
		return -1
	}
	return int(status[0] - '1')
}

// Compare the most specific declaration for each media group. Leave a group
// out of the structural differ when one side omits a schema for that media.
func releaseResponsePair(base, target *Spec, left, right *Response, hasDocuments bool, budget *int) (*Response, *Response, []string) {
	opaqueMedia := make(map[string]bool)
	leftContent, ok := releaseResponseContent(base, left, hasDocuments, budget, opaqueMedia)
	if !ok {
		return nil, nil, []string{""}
	}
	rightContent, ok := releaseResponseContent(target, right, hasDocuments, budget, opaqueMedia)
	if !ok {
		return nil, nil, []string{""}
	}
	keys := unionSortedKeys(leftContent, rightContent)
	leftView, rightView := *left, *right
	leftView.Content = make(map[string]*Schema, len(keys))
	rightView.Content = make(map[string]*Schema, len(keys))
	unverified := requestSortedKeys(opaqueMedia)
	// An opaque representation affects its exact media type and any
	// broader comparison group that includes it.
	affected := maps.Clone(opaqueMedia)
	for _, media := range unverified {
		major, _, _ := strings.Cut(media, "/")
		affected[major+"/*"] = true
		affected["*/*"] = true
	}
	for _, media := range keys {
		major, _, _ := strings.Cut(media, "/")
		if affected[media] || opaqueMedia[major+"/*"] || opaqueMedia["*/*"] {
			continue
		}
		a, before := effectiveMediaSchema(leftContent, media)
		b, after := effectiveMediaSchema(rightContent, media)
		if before && after && (a == nil) != (b == nil) {
			unverified = append(unverified, media)
			continue
		}
		if before {
			if a == nil {
				a = &Schema{}
			}
			leftView.Content[media] = a
		}
		if after {
			if b == nil {
				b = &Schema{}
			}
			rightView.Content[media] = b
		}
	}
	return &leftView, &rightView, unverified
}

func releaseResponseContent(spec *Spec, response *Response, hasDocuments bool, budget *int, opaqueMedia map[string]bool) (map[string]*Schema, bool) {
	if _, referenced := response.Raw["$ref"]; referenced || (hasDocuments && response.Raw == nil) {
		return nil, false
	}
	keys := requestSortedKeys(response.Content)
	var declaredContent map[string]any
	if rawContent, declared := response.Raw["content"]; declared {
		var ok bool
		declaredContent, ok = rawContent.(map[string]any)
		if !ok {
			return nil, false
		}
		keys = requestSortedKeys(declaredContent)
	}
	normalized := make(map[string]*Schema, len(keys))
	for _, raw := range keys {
		media, valid := contractMediaRange(raw)
		if !valid {
			base, _, parameterized := strings.Cut(raw, ";")
			media, valid = contractMediaRange(strings.TrimSpace(base))
			if !parameterized || !valid {
				return nil, false
			}
			opaqueMedia[media] = true
			continue
		}
		schema := response.Content[raw]
		if declaredContent != nil {
			container, ok := declaredContent[raw].(map[string]any)
			_, schemaDeclared := container["schema"]
			if !ok || (schemaDeclared && schema == nil) {
				return nil, false
			}
		}
		_, duplicate := normalized[media]
		if duplicate {
			return nil, false
		}
		normalized[media] = schema
		if !releaseResponseSchemaReady(spec, schema, false, 0, budget, make(map[*Schema]bool)) {
			opaqueMedia[media] = true
		}
	}
	return normalized, true
}

func releaseResponseSchemaReady(spec *Spec, schema *Schema, withinSchemaResource bool, depth int, budget *int, active map[*Schema]bool) bool {
	if schema == nil {
		return true
	}
	if dialect, declared := spec.Raw["jsonSchemaDialect"]; declared && !supportedResponseDialect(dialect) {
		return false
	}
	openAPI31 := strings.HasPrefix(spec.OpenAPIVersion(), "3.1.")
	resolved := schema
	for hops := 0; ; hops++ {
		if openAPI31 {
			// A resource ID changes the base URI for references below it.
			// Dynamic references require resolution in the evaluation scope.
			_, hasID := resolved.Raw["$id"]
			withinSchemaResource = withinSchemaResource || hasID
			if _, dynamic := resolved.Raw["$dynamicRef"]; dynamic {
				return false
			}
		}
		if resolved.Ref == "" {
			break
		}
		// OpenAPI 3.1 applies adjacent constraints alongside the reference.
		// Retained snapshots omit the raw keywords on the referencing schema.
		if openAPI31 && (withinSchemaResource || resolved.Raw == nil || schemaReferenceHasConstraints(resolved.Raw)) {
			return false
		}
		name, local := strings.CutPrefix(resolved.Ref, "#/components/schemas/")
		if !local || hops >= 8 || spec.Components[name] == nil {
			return false
		}
		resolved = spec.Components[name]
	}
	if dialect, declared := resolved.Raw["$schema"]; declared && !supportedResponseDialect(dialect) {
		return false
	}
	if active[resolved] {
		return true
	}
	properties := responseProperties(resolved, spec)
	*budget -= 1 + len(properties) + len(resolved.Required) + len(resolved.prefixItems) + len(resolved.patternProperties) +
		len(resolved.dependentSchemas) + len(resolved.conditionals) + len(resolved.OneOf)*len(resolved.OneOf) + len(resolved.AnyOf)*len(resolved.AnyOf) + len(resolved.allOf)*len(resolved.allOf)
	if *budget < 0 || depth >= maxSchemaComparisonDepth {
		return false
	}
	active[resolved] = true
	defer delete(active, resolved)
	for _, group := range []map[string]*Schema{properties, resolved.patternProperties, resolved.dependentSchemas, resolved.conditionals, resolved.unevaluated} {
		for _, key := range requestSortedKeys(group) {
			if !releaseResponseSchemaReady(spec, group[key], withinSchemaResource, depth+1, budget, active) {
				return false
			}
		}
	}
	for _, alternatives := range [][]*Schema{resolved.OneOf, resolved.AnyOf, resolved.allOf, resolved.prefixItems} {
		for _, child := range alternatives {
			if !releaseResponseSchemaReady(spec, child, withinSchemaResource, depth+1, budget, active) {
				return false
			}
		}
	}
	return (!responseMayBeType(resolved, "array") || releaseResponseSchemaReady(spec, resolved.Items, withinSchemaResource, depth+1, budget, active)) &&
		releaseResponseSchemaReady(spec, resolved.additionalProperties, withinSchemaResource, depth+1, budget, active) &&
		releaseResponseSchemaReady(spec, resolved.contains, withinSchemaResource, depth+1, budget, active) &&
		releaseResponseSchemaReady(spec, resolved.not, withinSchemaResource, depth+1, budget, active) &&
		releaseResponseSchemaReady(spec, resolved.propertyNames, withinSchemaResource, depth+1, budget, active)
}

const defaultOpenAPIResponseDialect = "https://spec.openapis.org/oas/3.1/dialect/base"

func responseDialect(raw any) string {
	dialect, _ := raw.(string)
	return strings.TrimSuffix(dialect, "#")
}

func supportedResponseDialect(raw any) bool {
	switch responseDialect(raw) {
	case defaultOpenAPIResponseDialect, "https://json-schema.org/draft/2020-12/schema":
		return true
	default:
		return false
	}
}

func releaseFindingSafe(f api.ReleaseDiffContractFinding) bool {
	if !requestMetadata(f.Path) || !requestMetadata(f.Method) || !requestMetadata(f.ResponseStatus) || !requestMetadata(f.MediaType) || !requestMetadata(f.Location) {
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
		// Keep confirmed authentication regressions visible through the detail cap.
		if aWeakened, bWeakened := a.AuthenticationWeakened(), b.AuthenticationWeakened(); aWeakened != bWeakened {
			if aWeakened {
				return -1
			}
			return 1
		}
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Method, b.Method), strings.Compare(a.ResponseStatus, b.ResponseStatus),
			strings.Compare(a.Location, b.Location), strings.Compare(a.Kind, b.Kind), strings.Compare(a.Side, b.Side),
			strings.Compare(a.MediaType, b.MediaType))
	}
	slices.SortStableFunc(findings, compare)
	count := len(findings)
	return findings[:min(count, api.ReleaseDiffContractFindingsMax)], count
}
