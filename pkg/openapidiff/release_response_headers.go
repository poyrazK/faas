package openapidiff

import (
	"maps"
	"reflect"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/net/http/httpguts"
)

type releaseResponseHeader struct {
	required    bool
	settings    map[string]any
	media       string
	schema      *Schema
	schemaKnown bool
}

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
		left, had := baseline[name]
		right, has := proposed[name]
		change := finding
		change.Location = "/headers/" + requestPointer(name)
		switch {
		case left.required && !has:
			change.Kind = "response_header_removed"
			out.Breaking = append(out.Breaking, change)
		case left.required && !right.required:
			change.Kind, change.Before, change.After = "response_header_required_removed", true, false
			out.Breaking = append(out.Breaking, change)
		case !had || !has:
			change.Kind = "response_header_changed"
			out.Unknowns = append(out.Unknowns, change)
		default:
			compareReleaseResponseHeader(base, target, left, right, change, out)
		}
	}
}

func compareReleaseResponseHeader(base, target *Spec, left, right releaseResponseHeader, change api.ReleaseDiffContractFinding, out *api.ReleaseDiffAPIContract) {
	if !left.schemaKnown || !right.schemaKnown {
		change.Kind = "response_header_comparison_incomplete"
		out.Unknowns = append(out.Unknowns, change)
		return
	}
	sameMedia := left.media == right.media
	sameSchema := sameMedia && schemaEquivalent(left.schema, right.schema, base, target, 0, schemaAnnotations{}, make(map[schemaRefPair]bool))
	if sameSchema && left.required == right.required && reflect.DeepEqual(left.settings, right.settings) {
		return
	}
	if sameMedia && !sameSchema && left.schema != nil && right.schema != nil {
		result := diffSchemaDepth(change.Path, change.Method, change.ResponseStatus, left.media, left.schema, right.schema, base, target, 0, make(map[responseSchemaPair]bool))
		if len(result.Breaks) != 0 {
			change.Kind = "response_header_schema_breaking"
			out.Breaking = append(out.Breaking, change)
			return
		}
	}
	change.Kind = "response_header_changed"
	out.Unknowns = append(out.Unknowns, change)
}

func releaseResponseHeaders(spec *Spec, response *Response, work *requestWork) (map[string]releaseResponseHeader, bool) {
	raw, present := response.Raw["headers"]
	if !present {
		return nil, true
	}
	headers, valid := raw.(map[string]any)
	if !valid || !work.use(len(headers)) {
		return nil, false
	}
	parser := requestParser{spec: spec, work: work, row: &RequestRoute{}}
	normalized := make(map[string]releaseResponseHeader, len(headers))
	for _, name := range requestSortedKeys(headers) {
		// OpenAPI ignores Content-Type in the response header map.
		if strings.EqualFold(name, "Content-Type") {
			continue
		}
		if !httpguts.ValidHeaderFieldName(name) || !work.metadata(name) {
			return nil, false
		}
		canonical := strings.ToLower(name)
		if _, duplicate := normalized[canonical]; duplicate {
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
		settings := maps.Clone(header)
		delete(settings, "required")
		delete(settings, "description")
		delete(settings, "example")
		delete(settings, "examples")
		schema, media, known := releaseHeaderSchema(spec, settings, work)
		normalized[canonical] = releaseResponseHeader{required: required, settings: settings, schema: schema, media: media, schemaKnown: known}
	}
	return normalized, true
}

// Remove the schema from the metadata comparison and resolve its meaning in
// the deployment document. A header may declare a schema or a single content
// media type with its own schema.
func releaseHeaderSchema(spec *Spec, settings map[string]any, work *requestWork) (*Schema, string, bool) {
	raw, declared := settings["schema"]
	delete(settings, "schema")
	var media string
	if value, hasContent := settings["content"]; hasContent {
		content, valid := value.(map[string]any)
		if declared || !valid || len(content) != 1 {
			return nil, "", false
		}
		for name, entry := range content {
			var validMedia bool
			media, validMedia = contractMediaRange(name)
			object, validObject := entry.(map[string]any)
			if !validMedia || !validObject {
				return nil, "", false
			}
			raw, declared = object["schema"]
			rest := maps.Clone(object)
			delete(rest, "schema")
			delete(rest, "example")
			delete(rest, "examples")
			settings["content"] = map[string]any{media: rest}
		}
	}
	if !declared {
		return nil, media, true
	}
	_, object := raw.(map[string]any)
	_, boolean := raw.(bool)
	validBoolean := boolean && strings.HasPrefix(spec.version, "3.1.")
	if !object && !validBoolean {
		return nil, media, false
	}
	schema, err := spec.schemaParser(releaseSchemaProjection).parseSchema(raw)
	if err != nil {
		return nil, media, false
	}
	remaining := api.RequestCompatibilityMaxNodes - work.nodes
	budget := remaining
	ready := releaseResponseSchemaReady(spec, schema, false, 0, &budget, make(map[*Schema]bool))
	return schema, media, work.use(remaining-budget) && ready
}
