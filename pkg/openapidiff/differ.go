package openapidiff

import (
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
)

// Compare walks two [Spec]s and emits one [SchemaBreak] per
// observed structural change. The differ is symmetric: identical
// inputs produce zero breaks; every break is a "baseline → proposed"
// delta the engine surfaces as a customer-facing message.
//
// The walk covers paths × methods × responses × content type
// schemas. Within each schema the differ recursively compares:
//
//  1. Type — string/object/integer/array/null. A type flip is the
//     most common wire break and the strongest signal.
//
//  2. Properties — added / removed. Added properties are NOT a
//     break (clients tolerate unknown fields by JSON Schema
//     convention), removed properties ARE a break (clients
//     expecting them will get null/undefined).
//
//  3. Required response guarantees — adding or removing a guarantee changes
//     the response shape expected by generated clients.
//
//  4. Nullability — flips. `nullable: true` ⇨ false (or vice
//     versa) on the schema itself, or on a property. The OpenAPI
//     3.1 `[T, 'null']` form is treated as `nullable: true` per
//     memory [pr-819-openapi-nullable-3-1] — the noise rule
//     guarantees [Load] collapses both forms to the same
//     [Schema.Nullable] value, so the differ never sees the
//     array form.
//
//  5. Items (array element type) — same rules as Type, applied
//     recursively. PR-2 does not diff Items' own Properties —
//     a JSON Schema array whose items are objects is unusual in
//     our REST surface, and the differ's recursion captures the
//     common "array of string" case.
//
// Property order and description whitespace are noise: the loader
// normalises both, so the differ never sees them as a difference.
//
// OneOf / AnyOf unions and unsupported raw schema facets are not classified
// as breaking or additive. Changes emit unknown findings rather than being
// silently treated as compatible or misreported as confirmed breaks.
// Compare is the legacy break-only view; callers making compatibility
// decisions should use [CompareDetailed] so they cannot drop unknowns.
func Compare(baseline, proposed *Spec) []SchemaBreak {
	return CompareDetailed(baseline, proposed).Breaks
}

// CompareDetailed compares the supported response-schema facets and reports
// changes to unsupported schema features separately from confirmed breaking
// changes. Callers deciding whether to allow a promotion must inspect both
// slices.
func CompareDetailed(baseline, proposed *Spec) SchemaComparison {
	return compareDetailed(baseline, proposed, false)
}

func compareDetailed(baseline, proposed *Spec, release bool) SchemaComparison {
	if baseline == nil || proposed == nil {
		return SchemaComparison{}
	}
	var result SchemaComparison
	var active map[responseSchemaPair]bool
	if release {
		active = make(map[responseSchemaPair]bool)
	}
	// Sort path keys for deterministic output (the engine sorts
	// its own emit too, but sorting here keeps Compare pure).
	pathKeys := unionSortedKeys(baseline.Paths, proposed.Paths)
	for _, pathKey := range pathKeys {
		basePI := baseline.Paths[pathKey]
		propPI := proposed.Paths[pathKey]
		// A path in proposed but not in baseline = NEW endpoint.
		// The engine treats new endpoints as a *positive* change,
		// not a break — clients discover the new path via the
		// response headers. PR-2 therefore emits no break for
		// path adds; the engine still surfaces the path in
		// Diff.Changes via its edge-rule walker.
		if basePI == nil {
			continue
		}
		if propPI == nil {
			// Path removed in proposed → every method's responses
			// are now missing. One break per method.
			methodKeys := unionSortedKeys(basePI.Methods)
			for _, method := range methodKeys {
				result.Breaks = append(result.Breaks, SchemaBreak{
					Path: pathKey, Method: method, Status: "",
					Kind:   SchemaKindFieldRemoved,
					Before: pathKey,
				})
			}
			continue
		}
		// Both present — walk methods.
		methodKeys := unionSortedKeys(basePI.Methods, propPI.Methods)
		for _, method := range methodKeys {
			baseOp := basePI.Methods[method]
			propOp := propPI.Methods[method]
			if baseOp == nil {
				// Method added — not a break.
				continue
			}
			if propOp == nil {
				result.Breaks = append(result.Breaks, SchemaBreak{
					Path: pathKey, Method: method, Status: "",
					Kind:   SchemaKindFieldRemoved,
					Before: method,
				})
				continue
			}
			// Both present — walk responses.
			statusKeys := unionSortedKeys(baseOp.Responses, propOp.Responses)
			for _, status := range statusKeys {
				baseResp := baseOp.Responses[status]
				propResp := propOp.Responses[status]
				if baseResp == nil {
					continue
				}
				if propResp == nil {
					// Status removed — every content type's schema
					// is gone. One break.
					result.Breaks = append(result.Breaks, SchemaBreak{
						Path: pathKey, Method: method, Status: status,
						Kind:   SchemaKindFieldRemoved,
						Before: status,
					})
					continue
				}
				ctKeys := unionSortedKeys(baseResp.Content, propResp.Content)
				for _, ct := range ctKeys {
					baseSch := baseResp.Content[ct]
					propSch := propResp.Content[ct]
					if baseSch == nil {
						continue
					}
					if propSch == nil {
						result.Breaks = append(result.Breaks, SchemaBreak{
							Path: pathKey, Method: method, Status: status, MediaType: ct,
							Kind:         SchemaKindFieldRemoved,
							PathInSchema: ct,
							Before:       ct,
						})
						continue
					}
					comparison := diffSchemaDepth(pathKey, method, status, ct, baseSch, propSch, baseline, proposed, 0, active)
					result.Breaks = append(result.Breaks, comparison.Breaks...)
					result.Unknowns = append(result.Unknowns, comparison.Unknowns...)
					result.narrowings = append(result.narrowings, comparison.narrowings...)
				}
			}
		}
	}
	sort.Slice(result.Unknowns, func(i, j int) bool {
		a, b := result.Unknowns[i], result.Unknowns[j]
		return strings.Join([]string{a.Path, a.Method, a.Status, a.PathInSchema, string(a.Code), a.MediaType}, "\x00") <
			strings.Join([]string{b.Path, b.Method, b.Status, b.PathInSchema, string(b.Code), b.MediaType}, "\x00")
	})
	return result
}

const maxSchemaComparisonDepth = 8

type responseSchemaPair struct {
	base, target *Schema
}

// diffSchemaDepth compares the resolved response schemas. Release diffs track
// pairs along the active path so a repeated pair does not duplicate findings.
// A nil active map selects the promotion comparison's existing depth limit.
func diffSchemaDepth(path, method, status, ct string, base, prop *Schema, baseSpec, propSpec *Spec, depth int, active map[responseSchemaPair]bool) SchemaComparison {
	release := active != nil
	if !release && depth >= maxSchemaComparisonDepth {
		return SchemaComparison{}
	}
	base = resolveRef(base, baseSpec)
	prop = resolveRef(prop, propSpec)
	var result SchemaComparison
	baseProperties, propProperties := base.Properties, prop.Properties
	baseRequired, propRequired := base.Required, prop.Required
	if release {
		pair := responseSchemaPair{base: base, target: prop}
		if active[pair] {
			return result
		}
		if depth >= maxSchemaComparisonDepth {
			result.Unknowns = append(result.Unknowns, SchemaUnknown{
				Path: path, Method: method, Status: status, MediaType: ct,
				Code: "response_comparison_incomplete",
			})
			return result
		}
		active[pair] = true
		defer delete(active, pair)
		base = flattenReleaseResponseObject(base, baseSpec)
		prop = flattenReleaseResponseObject(prop, propSpec)
		baseProperties, propProperties = responseProperties(base, baseSpec), responseProperties(prop, propSpec)
		baseRequired, propRequired = responseRequiredProperties(base, baseSpec), responseRequiredProperties(prop, propSpec)
	}
	// Type and nullability are directional for response documents.
	typeBreak := base.Type != prop.Type && base.Type != "" && prop.Type != ""
	baseNullable, propNullable := base.Nullable, prop.Nullable
	nullabilityBreak := baseNullable != propNullable
	typeUnverified := false
	if release {
		var baseKnown, propKnown bool
		baseNullable, baseKnown = responseDeclaredNullability(base, baseSpec)
		propNullable, propKnown = responseDeclaredNullability(prop, propSpec)
		nullabilityBreak = baseKnown && propKnown && !baseNullable && propNullable && prop.Type != "null"
		typeUnverified = (base.Type != prop.Type || base.Nullable != prop.Nullable) && propNullable &&
			(!baseKnown || !propKnown) && (!baseKnown || !baseNullable)
	}
	if release && base.Type != "" && prop.Type != "" {
		typeBreak = responseTypeWidens(base, prop, propSpec)
		if typeBreak && (responseSnapshotHasOpaqueFacets(prop) || responseHasTypeComposition(prop)) {
			typeBreak, typeUnverified = false, true
		}
		if !typeBreak && !nullabilityBreak && !typeUnverified && releaseSchemaPair(base, prop) && responseSchemaNarrows(base, prop, baseSpec, propSpec) {
			result.narrowings = append(result.narrowings, AdditiveChange{
				Kind: AdditiveResponseSchemaNarrowed, Path: path, Method: method, Status: status, MediaType: ct,
			})
		}
	}
	if typeBreak {
		result.Breaks = append(result.Breaks, SchemaBreak{
			Path: path, Method: method, Status: status, MediaType: ct,
			Kind: SchemaKindTypeChange, Before: base.Type, After: prop.Type,
		})
	}
	if nullabilityBreak {
		result.Breaks = append(result.Breaks, SchemaBreak{
			Path: path, Method: method, Status: status, MediaType: ct,
			Kind: SchemaKindNullabilityChange, Before: baseNullable, After: propNullable,
		})
	}
	// 3. Removed properties.
	for name := range baseProperties {
		if _, present := propProperties[name]; present {
			continue
		}
		location := schemaPropertyPath(name, release)
		if release && len(prop.allOf) != 0 {
			result.Unknowns = append(result.Unknowns, SchemaUnknown{
				Path: path, Method: method, Status: status, MediaType: ct,
				PathInSchema: location, Code: SchemaUnknownUnsupportedSchemaChange,
			})
			continue
		}
		result.Breaks = append(result.Breaks, SchemaBreak{
			Path: path, Method: method, Status: status, MediaType: ct,
			Kind: SchemaKindFieldRemoved, PathInSchema: location, Before: name,
		})
	}
	// 4. A required response property is a guarantee clients can rely on.
	// Removed declarations already receive a field_removed finding.
	baseReq := keySetString(baseRequired)
	propReq := keySetString(propRequired)
	for _, name := range propRequired {
		if _, alreadyRequired := baseReq[name]; alreadyRequired {
			continue
		}
		location := schemaPropertyPath(name, release)
		if release {
			_, baselineDeclared := baseProperties[name]
			_, targetDeclared := propProperties[name]
			// New declarations are already handled as property additions.
			if baselineDeclared || !targetDeclared {
				result.narrowings = append(result.narrowings, AdditiveChange{
					Kind: AdditiveOptionalMadeRequired, Path: path, Method: method, Status: status, MediaType: ct, PathInSchema: location,
				})
			}
			continue
		}
		result.Breaks = append(result.Breaks, SchemaBreak{
			Path: path, Method: method, Status: status, MediaType: ct,
			Kind: SchemaKindRequiredAdded, PathInSchema: location, After: name,
		})
	}
	for _, name := range baseRequired {
		if _, stillRequired := propReq[name]; stillRequired {
			continue
		}
		_, wasDeclared := baseProperties[name]
		if _, stillDeclared := propProperties[name]; !stillDeclared && (!release || wasDeclared) {
			continue
		}
		location := schemaPropertyPath(name, release)
		if release && len(prop.allOf) != 0 {
			result.Unknowns = append(result.Unknowns, SchemaUnknown{
				Path: path, Method: method, Status: status, MediaType: ct,
				PathInSchema: location, Code: SchemaUnknownUnsupportedSchemaChange,
			})
			continue
		}
		result.Breaks = append(result.Breaks, SchemaBreak{
			Path: path, Method: method, Status: status, MediaType: ct,
			Kind: SchemaKindRequiredRemoved, PathInSchema: location, Before: name,
		})
	}
	if release && responsePropertyAdditionUnclassified(base) {
		for name := range propProperties {
			if _, alreadyDeclared := baseProperties[name]; alreadyDeclared {
				continue
			}
			result.Unknowns = append(result.Unknowns, SchemaUnknown{
				Path: path, Method: method, Status: status, MediaType: ct,
				PathInSchema: schemaPropertyPath(name, release), Code: SchemaUnknownResponsePropertyAddition,
			})
		}
	}
	// Unsupported union changes cannot yet be classified as breaking or
	// additive. Other unsupported schema facets (enum, format, constraints,
	// composition, and so on) receive the same treatment at their own node.
	var unknownCode SchemaUnknownCode
	if hasSchemaUnion(base, prop) {
		unknownCode = schemaUnionUnknown(base, prop, baseSpec, propSpec)
	} else {
		unknownCode = schemaUnsupportedFacetUnknown(base, prop)
	}
	if unknownCode == "" && (len(base.allOf) != 0 || len(prop.allOf) != 0) &&
		!schemaAlternativesEqual(base.allOf, prop.allOf, baseSpec, propSpec, schemaAnnotations{}.at(base, prop), make(map[schemaRefPair]bool)) {
		unknownCode = SchemaUnknownUnsupportedSchemaChange
	}
	if unknownCode != "" {
		result.Unknowns = append(result.Unknowns, SchemaUnknown{
			Path: path, Method: method, Status: status, MediaType: ct,
			Code: unknownCode,
		})
	}
	if typeUnverified && unknownCode == "" {
		result.Unknowns = append(result.Unknowns, SchemaUnknown{
			Path: path, Method: method, Status: status, MediaType: ct,
			PathInSchema: "type", Code: SchemaUnknownUnsupportedSchemaChange,
		})
	}
	if releaseSchemaPair(base, prop) {
		if unknownCode == "" && !typeUnverified && (base.Type == "") != (prop.Type == "") {
			result.Unknowns = append(result.Unknowns, SchemaUnknown{
				Path: path, Method: method, Status: status, MediaType: ct,
				PathInSchema: "type", Code: SchemaUnknownUnsupportedSchemaChange,
			})
		}
		for _, keyword := range changedResponseSubschemas(base, prop, baseSpec, propSpec) {
			result.Unknowns = append(result.Unknowns, SchemaUnknown{
				Path: path, Method: method, Status: status, MediaType: ct,
				PathInSchema: keyword, Code: SchemaUnknownUnsupportedSchemaChange,
			})
		}
		if schemaItemsPresenceChanged(base, prop, schemaAnnotations{}.at(base, prop).items) && !releaseObjectItemsAdded(base, prop) {
			result.Unknowns = append(result.Unknowns, SchemaUnknown{
				Path: path, Method: method, Status: status, MediaType: ct,
				PathInSchema: "items", Code: SchemaUnknownUnsupportedSchemaChange,
			})
		}
	}
	baselineIncompleteAtNode := unknownCode == SchemaUnknownSchemaBaselineIncomplete
	// 5. Recurse into shared properties + Items.
	for name, baseChild := range baseProperties {
		if propChild, ok := propProperties[name]; ok {
			childPathInSchema := schemaPropertyPath(name, release)
			child := diffSchemaDepth(path, method, status, ct, baseChild, propChild, baseSpec, propSpec, depth+1, active)
			result.narrowings = appendNestedNarrowings(result.narrowings, child.narrowings, childPathInSchema)
			for _, b := range child.Breaks {
				b.PathInSchema = joinPath(childPathInSchema, b.PathInSchema)
				result.Breaks = append(result.Breaks, b)
			}
			for _, unknown := range child.Unknowns {
				if baselineIncompleteAtNode && unknown.Code == SchemaUnknownSchemaBaselineIncomplete {
					continue
				}
				unknown.PathInSchema = joinPath(childPathInSchema, unknown.PathInSchema)
				result.Unknowns = append(result.Unknowns, unknown)
			}
		}
	}
	if base.Items != nil && prop.Items != nil && (!release || comparableResponseArrayItems(base, prop)) {
		child := diffSchemaDepth(path, method, status, ct, base.Items, prop.Items, baseSpec, propSpec, depth+1, active)
		if release && len(child.Breaks) != 0 && (responseSnapshotHasOpaqueFacets(base) || responseSnapshotHasOpaqueFacets(prop)) {
			// Opaque array assertions may rule out the affected elements.
			result.Unknowns = append(result.Unknowns, SchemaUnknown{
				Path: path, Method: method, Status: status, MediaType: ct,
				PathInSchema: "items", Code: SchemaUnknownUnsupportedSchemaChange,
			})
			child.Breaks = nil
		}
		result.narrowings = appendNestedNarrowings(result.narrowings, child.narrowings, "items")
		for _, b := range child.Breaks {
			b.PathInSchema = joinPath("items", b.PathInSchema)
			result.Breaks = append(result.Breaks, b)
		}
		for _, unknown := range child.Unknowns {
			if baselineIncompleteAtNode && unknown.Code == SchemaUnknownSchemaBaselineIncomplete {
				continue
			}
			unknown.PathInSchema = joinPath("items", unknown.PathInSchema)
			result.Unknowns = append(result.Unknowns, unknown)
		}
	}
	return result
}

func appendNestedNarrowings(out, nested []AdditiveChange, parent string) []AdditiveChange {
	for _, change := range nested {
		change.PathInSchema = joinPath(parent, change.PathInSchema)
		out = append(out, change)
	}
	return out
}

func responseAllowsType(schema *Schema, kind string) bool {
	return schema.Type == kind || (schema.Type == "number" && kind == "integer") || (schema.Nullable && kind == "null")
}

// An enum can rule out every value of a newly declared response type.
func responseTypeWidens(base, prop *Schema, propSpec *Spec) bool {
	if responseAllowsType(base, prop.Type) {
		return false
	}
	if base.Type == "integer" && prop.Type == "number" && responseNumbersAreIntegral(prop, propSpec, 0) {
		return false
	}
	values, hasEnum := prop.Raw["enum"].([]any)
	if !hasEnum {
		return true
	}
	for _, value := range values {
		kind := responseEnumValueType(value)
		// Report nullable types separately unless null is the primary type.
		if kind == "" || (kind != "null" || prop.Type == "null") && responseAllowsType(prop, kind) && !responseAllowsType(base, kind) {
			return true
		}
	}
	return false
}

func responseNumbersAreIntegral(schema *Schema, spec *Spec, depth int) bool {
	schema = resolveRef(schema, spec)
	if schema == nil || schema.Ref != "" || depth >= maxSchemaComparisonDepth {
		return false
	}
	if schema.Type == "integer" {
		return true
	}
	if multiple := requestNumber(schema.Raw["multipleOf"]); multiple != nil && multiple.Sign() > 0 && multiple.IsInt() {
		return true
	}
	minimum, maximum := requestNumber(schema.Raw["minimum"]), requestNumber(schema.Raw["maximum"])
	if minimum != nil && maximum != nil && minimum.IsInt() && minimum.Cmp(maximum) == 0 {
		return true
	}
	// A single conjunct restricting numeric values to integers is enough.
	return slices.ContainsFunc(schema.allOf, func(child *Schema) bool {
		return responseNumbersAreIntegral(child, spec, depth+1)
	})
}

func responseHasTypeComposition(schema *Schema) bool {
	return len(schema.allOf) != 0 || len(schema.OneOf) != 0 || len(schema.AnyOf) != 0 ||
		schema.not != nil || len(schema.conditionals) != 0
}

func responseEnumValueType(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	number := requestNumber(value)
	if number == nil {
		return ""
	}
	if number.IsInt() {
		return "integer"
	}
	return "number"
}

func responseDeclaredNullability(schema *Schema, spec *Spec) (nullable, known bool) {
	nullable, known = responseNullability(schema, spec, 0)
	declared := schema.Type != "" || len(schemaTypeList(schema.Raw["type"])) != 0
	return nullable, known && (!nullable || declared)
}

func responseNullability(schema *Schema, spec *Spec, depth int) (nullable, known bool) {
	schema = resolveRef(schema, spec)
	if schema == nil || schema.Ref != "" || depth >= maxSchemaComparisonDepth {
		return true, false
	}
	openAPI31 := strings.HasPrefix(spec.OpenAPIVersion(), "3.1.")
	if values, hasEnum := schema.Raw["enum"].([]any); hasEnum && !slices.Contains(values, nil) {
		return false, true
	}
	if value, hasConst := schema.Raw["const"]; openAPI31 && hasConst && value != nil {
		return false, true
	}
	if schema.Type != "" {
		if !responseAllowsType(schema, "null") {
			return false, true
		}
	} else if types := schemaTypeList(schema.Raw["type"]); openAPI31 && len(types) != 0 && !slices.Contains(types, "null") {
		return false, true
	}
	if schema.not != nil {
		excluded, known := responseNullability(schema.not, spec, depth+1)
		if !known || excluded {
			return !known, known
		}
	}
	if responseSnapshotHasOpaqueFacets(schema) || len(schema.OneOf) != 0 || len(schema.AnyOf) != 0 ||
		len(schema.allOf) != 0 || len(schema.conditionals) != 0 {
		return true, false
	}
	return true, true
}

func responseSnapshotHasOpaqueFacets(schema *Schema) bool {
	return schema.projection == snapshotSchemaProjection && schema.Raw == nil &&
		schema.UnsupportedFacetsSHA256 != emptyUnsupportedFacetsSHA256
}

// Record a compatible refinement when the response's declared types narrow
// and the remaining assertions compare equal.
func responseSchemaNarrows(base, prop *Schema, baseSpec, propSpec *Spec) bool {
	baseNullable, baseKnown := responseDeclaredNullability(base, baseSpec)
	propNullable, propKnown := responseDeclaredNullability(prop, propSpec)
	nullRemoved := baseKnown && propKnown && baseNullable && !propNullable
	if !nullRemoved && (!responseTypeWidens(prop, base, baseSpec) || responseHasTypeComposition(base)) {
		return false
	}
	narrowed := *base
	narrowed.Type, narrowed.Nullable = prop.Type, prop.Nullable
	return schemaEquivalent(&narrowed, prop, baseSpec, propSpec, 0, schemaAnnotations{}, make(map[schemaRefPair]bool))
}

// schemaUnionUnknown reports whether either union kind or any alternative's
// observable schema shape changed. Union order is ignored because oneOf and
// anyOf alternative order has no validation meaning. Raw facets outside the
// structural differ are compared inside alternatives so an enum, format, or
// discriminator edit is not presented as a clean comparison. A snapshot
// without the opaque facet marker is incomplete when it contains a union.
func schemaUnionUnknown(base, prop *Schema, baseSpec, propSpec *Spec) SchemaUnknownCode {
	if base == nil || prop == nil {
		if base != prop {
			return SchemaUnknownUnsupportedUnionChange
		}
		return ""
	}
	if !hasSchemaUnion(base, prop) {
		return ""
	}
	seen := make(map[schemaRefPair]bool)
	annotations := schemaAnnotations{}.at(base, prop)
	if (len(base.OneOf) > 0 || len(prop.OneOf) > 0) && !schemaAlternativesEqual(base.OneOf, prop.OneOf, baseSpec, propSpec, annotations, seen) {
		return SchemaUnknownUnsupportedUnionChange
	}
	if (len(base.AnyOf) > 0 || len(prop.AnyOf) > 0) && !schemaAlternativesEqual(base.AnyOf, prop.AnyOf, baseSpec, propSpec, annotations, seen) {
		return SchemaUnknownUnsupportedUnionChange
	}
	if schemaDialectsDiffer(base, prop) || !reflect.DeepEqual(schemaUnsupportedFacets(base), schemaUnsupportedFacets(prop)) {
		return SchemaUnknownUnsupportedUnionChange
	}
	if base.UnsupportedFacetsSHA256 != "" && prop.UnsupportedFacetsSHA256 != "" &&
		base.UnsupportedFacetsSHA256 != prop.UnsupportedFacetsSHA256 {
		return SchemaUnknownUnsupportedUnionChange
	}
	if base.UnsupportedFacetsSHA256 == "" || prop.UnsupportedFacetsSHA256 == "" {
		return SchemaUnknownUnionBaselineIncomplete
	}
	return ""
}

func hasSchemaUnion(base, prop *Schema) bool {
	return base != nil && prop != nil &&
		(len(base.OneOf) > 0 || len(base.AnyOf) > 0 || len(prop.OneOf) > 0 || len(prop.AnyOf) > 0)
}

func schemaUnsupportedFacetUnknown(base, prop *Schema) SchemaUnknownCode {
	if base == nil || prop == nil {
		return ""
	}
	if schemaDialectsDiffer(base, prop) {
		return SchemaUnknownUnsupportedSchemaChange
	}
	// Normal loaded and current snapshots have fingerprints. This is the
	// reliable path: raw facet values remain absent from persisted reports.
	if base.UnsupportedFacetsSHA256 != "" && prop.UnsupportedFacetsSHA256 != "" {
		if base.UnsupportedFacetsSHA256 != prop.UnsupportedFacetsSHA256 {
			return SchemaUnknownUnsupportedSchemaChange
		}
		return ""
	}

	baseFacets, propFacets := schemaUnsupportedFacets(base), schemaUnsupportedFacets(prop)
	// Hand-built Specs and live LoadBytes results can still be compared from
	// their raw maps when both sides retain them.
	if base.Raw != nil && prop.Raw != nil {
		if !reflect.DeepEqual(baseFacets, propFacets) {
			return SchemaUnknownUnsupportedSchemaChange
		}
		return ""
	}

	// A snapshot with neither raw values nor a fingerprint cannot prove that
	// unsupported facets were absent. Report incompleteness even when the
	// proposed schema has no such facets, since they may have been removed.
	return SchemaUnknownSchemaBaselineIncomplete
}

// These subschemas affect which responses the schema accepts. Record edits
// even when their compatibility is unclassified.
func changedResponseSubschemas(base, prop *Schema, baseSpec, propSpec *Spec) []string {
	var changed []string
	activeRefs := make(map[schemaRefPair]bool)
	annotations := schemaAnnotations{}.at(base, prop)
	if !schemaAdditionalPropertiesEqual(base, prop, baseSpec, propSpec, 0, annotations, activeRefs) {
		changed = append(changed, "additionalProperties")
	}
	if !schemaPrefixItemsEqual(base.prefixItems, prop.prefixItems, baseSpec, propSpec, 0, activeRefs) {
		changed = append(changed, "prefixItems")
	}
	if !schemaEquivalent(base.contains, prop.contains, baseSpec, propSpec, 0, schemaAnnotations{}, activeRefs) {
		changed = append(changed, "contains")
	}
	if !schemaEquivalent(base.not, prop.not, baseSpec, propSpec, 0, schemaAnnotations{}, activeRefs) {
		changed = append(changed, "not")
	}
	if !schemaEquivalent(base.propertyNames, prop.propertyNames, baseSpec, propSpec, 0, schemaAnnotations{}, activeRefs) {
		changed = append(changed, "propertyNames")
	}
	if !schemaMapsEqual(base.patternProperties, prop.patternProperties, baseSpec, propSpec, 0, schemaAnnotations{}, activeRefs) {
		changed = append(changed, "patternProperties")
	}
	if !schemaMapsEqual(base.dependentSchemas, prop.dependentSchemas, baseSpec, propSpec, 0, annotations, activeRefs) {
		changed = append(changed, "dependentSchemas")
	}
	for _, group := range []struct {
		before, after map[string]*Schema
		annotations   schemaAnnotations
	}{
		{before: base.conditionals, after: prop.conditionals, annotations: annotations},
		{before: base.unevaluated, after: prop.unevaluated},
	} {
		for _, keyword := range unionSortedKeys(group.before, group.after) {
			before, after := group.before[keyword], group.after[keyword]
			_, baselineDeclared := base.Raw[keyword]
			_, targetDeclared := prop.Raw[keyword]
			// A declared value with no parsed schema is covered by the opaque
			// fingerprint comparison.
			if (baselineDeclared && before == nil) || (targetDeclared && after == nil) {
				continue
			}
			if !schemaEquivalent(before, after, baseSpec, propSpec, 0, group.annotations, activeRefs) {
				changed = append(changed, keyword)
			}
		}
	}
	return changed
}

func schemaAdditionalPropertiesEqual(base, prop *Schema, baseSpec, propSpec *Spec, depth int, annotations schemaAnnotations, activeRefs map[schemaRefPair]bool) bool {
	before, after := base.additionalProperties, prop.additionalProperties
	if !annotations.properties && (before == nil) != (after == nil) {
		if before == nil {
			return schemaUnconstrained(resolveRef(after, propSpec))
		}
		return schemaUnconstrained(resolveRef(before, baseSpec))
	}
	return schemaEquivalent(before, after, baseSpec, propSpec, depth, schemaAnnotations{}, activeRefs)
}

func schemaMapsEqual(base, prop map[string]*Schema, baseSpec, propSpec *Spec, depth int, annotations schemaAnnotations, activeRefs map[schemaRefPair]bool) bool {
	if len(base) != len(prop) {
		return false
	}
	for name, child := range base {
		target, exists := prop[name]
		if !exists || !schemaEquivalent(child, target, baseSpec, propSpec, depth, annotations, activeRefs) {
			return false
		}
	}
	return true
}

func schemaPrefixItemsEqual(base, prop []*Schema, baseSpec, propSpec *Spec, depth int, activeRefs map[schemaRefPair]bool) bool {
	if len(base) != len(prop) {
		return false
	}
	for i, item := range base {
		if !schemaEquivalent(item, prop[i], baseSpec, propSpec, depth, schemaAnnotations{}, activeRefs) {
			return false
		}
	}
	return true
}

func schemaAlternativesEqual(base, prop []*Schema, baseSpec, propSpec *Spec, annotations schemaAnnotations, activeRefs map[schemaRefPair]bool) bool {
	if len(base) != len(prop) {
		return false
	}
	matched := make([]bool, len(prop))
	for _, baseSchema := range base {
		found := false
		for i, propSchema := range prop {
			if matched[i] || !schemaEquivalent(baseSchema, propSchema, baseSpec, propSpec, 0, annotations, activeRefs) {
				continue
			}
			matched[i] = true
			found = true
			break
		}
		if !found {
			return false
		}
	}
	return true
}

type schemaRefPair struct {
	baseline, proposed string
	annotations        schemaAnnotations
}

func schemaEquivalent(base, prop *Schema, baseSpec, propSpec *Spec, depth int, annotations schemaAnnotations, activeRefs map[schemaRefPair]bool) bool {
	const maxComparisonDepth = 16
	if base == nil || prop == nil {
		return base == prop
	}
	if depth >= maxComparisonDepth {
		return false // uncertainty at the containing union is safer than a clean result.
	}
	if base.Ref != "" || prop.Ref != "" {
		pair := schemaRefPair{baseline: base.Ref, proposed: prop.Ref, annotations: annotations}
		if activeRefs[pair] {
			return true
		}
		activeRefs[pair] = true
		defer delete(activeRefs, pair)
	}
	base = resolveRef(base, baseSpec)
	prop = resolveRef(prop, propSpec)
	if base == nil || prop == nil {
		return base == prop
	}
	baseProperties, propProperties := base.Properties, prop.Properties
	baseRequired, propRequired := base.Required, prop.Required
	if releaseSchemaPair(base, prop) {
		baseProperties, propProperties = responseProperties(base, baseSpec), responseProperties(prop, propSpec)
		baseRequired, propRequired = responseRequiredProperties(base, baseSpec), responseRequiredProperties(prop, propSpec)
	}
	if base.Type != prop.Type || base.Nullable != prop.Nullable || base.Ref != prop.Ref ||
		!equalSchemaStrings(baseRequired, propRequired) ||
		(base.UnsupportedFacetsSHA256 != "" && prop.UnsupportedFacetsSHA256 != "" &&
			base.UnsupportedFacetsSHA256 != prop.UnsupportedFacetsSHA256) ||
		schemaDialectsDiffer(base, prop) ||
		!reflect.DeepEqual(schemaUnsupportedFacets(base), schemaUnsupportedFacets(prop)) ||
		!schemaMapsEqual(baseProperties, propProperties, baseSpec, propSpec, depth+1, schemaAnnotations{}, activeRefs) {
		return false
	}
	// In-place alternatives share annotations. Properties and array
	// subschemas apply to child instances with their own annotation scope.
	annotations = annotations.at(base, prop)
	if schemaItemsPresenceChanged(base, prop, annotations.items) ||
		(base.Items != nil && prop.Items != nil && !schemaEquivalent(base.Items, prop.Items, baseSpec, propSpec, depth+1, schemaAnnotations{}, activeRefs)) {
		return false
	}
	if !schemaAdditionalPropertiesEqual(base, prop, baseSpec, propSpec, depth+1, annotations, activeRefs) ||
		!schemaPrefixItemsEqual(base.prefixItems, prop.prefixItems, baseSpec, propSpec, depth+1, activeRefs) ||
		!schemaEquivalent(base.contains, prop.contains, baseSpec, propSpec, depth+1, schemaAnnotations{}, activeRefs) ||
		!schemaEquivalent(base.not, prop.not, baseSpec, propSpec, depth+1, schemaAnnotations{}, activeRefs) ||
		!schemaEquivalent(base.propertyNames, prop.propertyNames, baseSpec, propSpec, depth+1, schemaAnnotations{}, activeRefs) ||
		!schemaMapsEqual(base.patternProperties, prop.patternProperties, baseSpec, propSpec, depth+1, schemaAnnotations{}, activeRefs) ||
		!schemaMapsEqual(base.unevaluated, prop.unevaluated, baseSpec, propSpec, depth+1, schemaAnnotations{}, activeRefs) ||
		!schemaMapsEqual(base.dependentSchemas, prop.dependentSchemas, baseSpec, propSpec, depth+1, annotations, activeRefs) ||
		!schemaMapsEqual(base.conditionals, prop.conditionals, baseSpec, propSpec, depth+1, annotations, activeRefs) ||
		!schemaAlternativesEqual(base.OneOf, prop.OneOf, baseSpec, propSpec, annotations, activeRefs) ||
		!schemaAlternativesEqual(base.AnyOf, prop.AnyOf, baseSpec, propSpec, annotations, activeRefs) ||
		!schemaAlternativesEqual(base.allOf, prop.allOf, baseSpec, propSpec, annotations, activeRefs) {
		return false
	}
	return true
}

// OpenAPI 3.0 write-only properties apply to the request contract.
func responseProperties(schema *Schema, spec *Spec) map[string]*Schema {
	if !responseMayBeType(schema, "object") {
		return nil
	}
	if !releaseOpenAPI30(schema, spec) {
		return schema.Properties
	}
	var visible map[string]*Schema
	for name, property := range schema.Properties {
		if responsePropertyWriteOnly(property, spec) {
			if visible == nil {
				visible = maps.Clone(schema.Properties)
			}
			delete(visible, name)
		}
	}
	if visible == nil {
		return schema.Properties
	}
	return visible
}

func responseRequiredProperties(schema *Schema, spec *Spec) []string {
	if !responseMayBeType(schema, "object") {
		return nil
	}
	if !releaseOpenAPI30(schema, spec) {
		return schema.Required
	}
	return slices.DeleteFunc(slices.Clone(schema.Required), func(name string) bool {
		return responsePropertyWriteOnly(schema.Properties[name], spec)
	})
}

func responseMayBeType(schema *Schema, kind string) bool {
	switch schema.Type {
	case "object", "array", "boolean", "integer", "null", "number", "string":
		return schema.Type == kind
	}
	types := schemaTypeList(schema.Raw["type"])
	// A schema without a usable type may accept values of any type.
	return len(types) == 0 || slices.Contains(types, kind)
}

func comparableResponseArrayItems(base, prop *Schema) bool {
	return responseMayBeType(base, "array") && responseMayBeType(prop, "array")
}

func responseArrayAlwaysEmpty(schema *Schema) bool {
	maxItems := requestNumber(schema.Raw["maxItems"])
	return maxItems != nil && maxItems.Sign() == 0
}

func releaseOpenAPI30(schema *Schema, spec *Spec) bool {
	return schema.projection == releaseSchemaProjection && spec != nil && strings.HasPrefix(spec.version, "3.0.")
}

func responsePropertyWriteOnly(property *Schema, spec *Spec) bool {
	property = resolveRef(property, spec)
	if property == nil {
		return false
	}
	writeOnly, _ := property.Raw["writeOnly"].(bool)
	return writeOnly
}

func equalSchemaStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	aCopy, bCopy := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(aCopy)
	sort.Strings(bCopy)
	for i := range aCopy {
		if aCopy[i] != bCopy[i] {
			return false
		}
	}
	return true
}

// A property absent from the baseline's declarations may already be
// constrained by another keyword. Retained snapshots can only prove an open
// baseline when their fingerprint records no unsupported facets.
func responsePropertyAdditionUnclassified(base *Schema) bool {
	if base.Raw == nil {
		return base.UnsupportedFacetsSHA256 != emptyUnsupportedFacetsSHA256
	}
	for _, key := range []string{"additionalProperties", "unevaluatedProperties"} {
		raw, present := base.Raw[key]
		if !present {
			continue
		}
		switch value := raw.(type) {
		case bool:
			if !value {
				return true
			}
		case map[string]any:
			if len(value) != 0 {
				return true
			}
		default:
			return true
		}
	}
	if patterns, ok := base.Raw["patternProperties"]; ok {
		if entries, object := patterns.(map[string]any); !object || len(entries) != 0 {
			return true
		}
	}
	for _, key := range []string{"allOf", "anyOf", "oneOf", "not", "if", "dependentSchemas", "dependentRequired", "propertyNames", "maxProperties", "enum", "const"} {
		if _, present := base.Raw[key]; present {
			return true
		}
	}
	return false
}

func releaseSchemaPair(base, prop *Schema) bool {
	return base.projection == releaseSchemaProjection && prop.projection == releaseSchemaProjection
}

type schemaAnnotations struct {
	items, properties bool
}

func (scope schemaAnnotations) at(base, prop *Schema) schemaAnnotations {
	_, beforeItems := base.Raw["unevaluatedItems"]
	_, afterItems := prop.Raw["unevaluatedItems"]
	_, beforeProperties := base.Raw["unevaluatedProperties"]
	_, afterProperties := prop.Raw["unevaluatedProperties"]
	return schemaAnnotations{
		items:      scope.items || beforeItems || afterItems,
		properties: scope.properties || beforeProperties || afterProperties,
	}
}

func schemaDialectsDiffer(base, prop *Schema) bool {
	return base.dialect != "" && prop.dialect != "" && base.dialect != prop.dialect
}

// Adding an object-valued items schema can refine the response shape when
// the array has no unevaluatedItems constraint depending on its annotations.
func releaseObjectItemsAdded(base, prop *Schema) bool {
	_, object := prop.Raw["items"].(map[string]any)
	return base.Items == nil && object && !schemaAnnotations{}.at(base, prop).items && schemaItemsPresenceChanged(base, prop, false)
}

func schemaItemsPresenceChanged(base, prop *Schema, observeItems bool) bool {
	if (base.Items == nil) == (prop.Items == nil) {
		return false
	}
	if releaseSchemaPair(base, prop) && (responseArrayAlwaysEmpty(base) || responseArrayAlwaysEmpty(prop)) {
		// A change in whether elements are possible is covered by maxItems.
		return false
	}
	if observeItems || !releaseSchemaPair(base, prop) {
		return true
	}
	items := base.Items
	if items == nil {
		items = prop.Items
	}
	// Omitted items and an unconstrained items schema accept the same
	// elements. An explicit schema can still contribute an annotation.
	return !schemaUnconstrained(items)
}

func schemaUnconstrained(schema *Schema) bool {
	return schema.Type == "" && schema.Ref == "" && !schema.Nullable &&
		len(schema.Properties) == 0 && len(schema.Required) == 0 && schema.Items == nil &&
		len(schema.OneOf) == 0 && len(schema.AnyOf) == 0 && len(schema.allOf) == 0 &&
		schema.additionalProperties == nil && len(schema.prefixItems) == 0 &&
		schema.contains == nil && schema.not == nil && schema.propertyNames == nil &&
		len(schema.patternProperties) == 0 && len(schema.unevaluated) == 0 && len(schema.dependentSchemas) == 0 &&
		len(schema.conditionals) == 0 && schema.UnsupportedFacetsSHA256 == emptyUnsupportedFacetsSHA256
}

func schemaUnsupportedFacets(schema *Schema) map[string]any {
	if schema == nil || len(schema.Raw) == 0 {
		return nil
	}
	out := make(map[string]any)
	for key, value := range schema.Raw {
		switch key {
		case "$ref", "nullable", "description", "properties", "required", "oneOf", "anyOf", "items":
			continue
		case "allOf":
			if len(schema.allOf) == 0 {
				out[key] = value
			}
		case "prefixItems":
			if len(schema.prefixItems) == 0 {
				out[key] = value
			}
		case "additionalProperties":
			if schema.additionalProperties == nil {
				out[key] = value
			}
		case "$schema":
			if schema.dialect == "" || responseDialect(value) != schema.dialect {
				out[key] = value
			}
		case "contains":
			if schema.contains == nil {
				out[key] = value
			}
		case "not":
			if schema.not == nil {
				out[key] = value
			}
		case "propertyNames":
			if schema.propertyNames == nil {
				out[key] = value
			}
		case "patternProperties":
			if len(schema.patternProperties) == 0 {
				out[key] = value
			}
		case "dependentSchemas":
			if len(schema.dependentSchemas) == 0 {
				out[key] = value
			}
		case "if", "then", "else":
			if schema.conditionals[key] == nil {
				out[key] = value
			}
		case "title":
			if schema.projection != releaseSchemaProjection {
				out[key] = value
			}
		case "unevaluatedItems", "unevaluatedProperties":
			if schema.unevaluated[key] == nil {
				out[key] = value
			}
		case "type":
			if schema.projection == snapshotSchemaProjection {
				continue
			}
			if types := schemaTypeList(value); types != nil {
				if schema.Type == "" {
					alternatives := slices.Clone(types)
					sort.Strings(alternatives)
					out[key] = alternatives
				}
			} else if _, scalar := value.(string); !scalar {
				out[key] = value
			}
		default:
			out[key] = value
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// resolveRef follows a $ref chain against the parent Spec's
// Components. Cycles are broken at depth 8 (the OpenAPI
// ecosystem does not allow arbitrary nesting; deeper chains
// indicate a malformed spec). When the ref can't be resolved,
// the schema is returned unchanged — the loader's error path
// would have surfaced the malformed spec, so this is a
// defensive no-op.
func resolveRef(s *Schema, spec *Spec) *Schema {
	const maxDepth = 8
	for i := 0; i < maxDepth && s != nil && s.Ref != ""; i++ {
		name := strings.TrimPrefix(s.Ref, "#/components/schemas/")
		if spec == nil {
			return s
		}
		target, ok := spec.Components[name]
		if !ok {
			return s
		}
		s = target
	}
	return s
}

var responsePropertyPathEscaper = strings.NewReplacer("\\", "\\\\", ".", "\\.")

// Escape literal path separators in release findings so a property name
// cannot share the finding location of a different, nested property.
func schemaPropertyPath(name string, release bool) string {
	if release {
		name = responsePropertyPathEscaper.Replace(name)
	}
	return "properties." + name
}

// joinPath prepends a parent property path to a child path
// while preserving the dot-separated shape. Both inputs may
// be empty; the result collapses cleanly.
func joinPath(parent, child string) string {
	switch {
	case parent == "":
		return child
	case child == "":
		return parent
	default:
		return parent + "." + child
	}
}

// unionSortedKeys returns the sorted union of keys across the
// given string-keyed maps. nil maps are treated as empty.
func unionSortedKeys[V any](maps ...map[string]V) []string {
	seen := map[string]struct{}{}
	for _, m := range maps {
		for k := range m {
			seen[k] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// keySetString returns a set (map) view of a string slice. nil
// and empty inputs both yield an empty (non-nil) map.
func keySetString(s []string) map[string]struct{} {
	out := make(map[string]struct{}, len(s))
	for _, v := range s {
		out[v] = struct{}{}
	}
	return out
}
