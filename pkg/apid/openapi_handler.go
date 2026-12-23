// Package apid hosts small read-only HTTP handlers that don't belong on
// cmd/apid (the route table) but are still server-internal.
//
// openapi_handler.go serves the customer-facing OpenAPI spec at
// GET /v1/openapi.{yaml,json}. Both endpoints are anonymous — SDK
// generators and curl users must reach the spec without a Bearer key.
// The spec is embedded at build time so the binary is self-contained
// and a deployed apid always serves the exact spec that matches its
// built-in handler set (the spec_compliance_test.go AST gate keeps them
// in sync at PR time).
package apid

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/onebox-faas/faas/pkg/httpsec"
	"gopkg.in/yaml.v3"
)

// openapiYAML is the embedded OpenAPI 3.1 spec for the /v1/* surface.
// The file at pkg/apid/openapi.yaml is generated from api/openapi.yaml
// by `make spec-check` (see Makefile target). The copy is needed because
// `//go:embed` only resolves paths inside the package directory.
//
//go:embed openapi.yaml
var openapiYAML []byte

// OpenAPIYAML returns the raw YAML bytes of the embedded spec. Exported
// so cmd/apid (the route registration) can reuse the same source of
// truth if it ever needs to (e.g. serving the spec from a different
// listener).
func OpenAPIYAML() []byte { return openapiYAML }

// Convert the embedded spec only when the JSON endpoint is requested, then
// share the result across requests. This package is also linked into vmmd's
// jail mount helper: eager YAML conversion added about 82 ms to every helper
// process on the SSD compute node, even though it never serves this endpoint.
// Indexed like publicSpecs.
var openapiJSON [visibilityVariants]struct {
	once sync.Once
	body []byte
}

// Swagger UI is vendored (pkg/apid/docsassets, served by apid) so the page
// needs no third-party script or style host. The paths repeat docsassets'
// constants instead of importing it, which would link 1.6 MB of browser code
// into every binary that uses this package; a test keeps them equal.
const (
	swaggerUIDistVersion = "5.17.14"
	swaggerUIBundlePath  = "/docs/assets/swagger-ui-bundle-5.17.14.js"
	swaggerUICSSPath     = "/docs/assets/swagger-ui-5.17.14.css"
	swaggerUIBundleSRI   = "sha384-wmyclcVGX/WhUkdkATwhaK1X1JtiNrr2EoYJ+diV3vj4v6OC5yCeSu+yW13SYJep"
	swaggerUICSSSRI      = "sha384-wxLW6kwyHktdDGr6Pv1zgm/VGJh99lfUbzSn6HNHBENZlCN7W602k9VkGdxuFvPn"
)

func mustMarshalJSON(yamlBytes []byte) []byte {
	var doc any
	if err := yaml.Unmarshal(yamlBytes, &doc); err != nil {
		// Should be caught at PR time by `make spec-check` (vacuum
		// parse + AST gate). If we land here the spec is malformed;
		// fall back to a structured error envelope so the runtime
		// surfaces it rather than panicking on nil.
		return []byte(`{"error":"openapi spec is malformed at build time"}`)
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return []byte(`{"error":"openapi spec is malformed at build time"}`)
	}
	return body
}

func openAPIJSONBytes() []byte { return openAPIJSONBytesFor(Visibility{}) }

func openAPIJSONBytesFor(v Visibility) []byte {
	spec := &openapiJSON[v.index()]
	spec.once.Do(func() {
		spec.body = mustMarshalJSON(PublicOpenAPIYAMLFor(v))
	})
	return spec.body
}

// OpenAPIJSONSHA256 returns the hex SHA-256 checksum of the exact bytes served
// by GET /v1/openapi.json. The docs page publishes this value so clients and
// CI can verify that Swagger UI is rendering the deployed document.
func OpenAPIJSONSHA256() string { return openAPIJSONSHA256For(Visibility{}) }

func openAPIJSONSHA256For(v Visibility) string {
	sum := sha256.Sum256(openAPIJSONBytesFor(v))
	return hex.EncodeToString(sum[:])
}

// OpenAPI serves the anonymous spec and API reference. Monetization reports
// whether API monetization is released (ADR-20261018090210) and
// RealtimePreview whether every account sees the realtime preview
// (ADR-20261019102657); both are read per request, and nil keeps the feature
// hidden. Hidden returns the paths to leave out, those of capabilities off by
// default (ADR-20261023115741), with a key naming that set; nil hides none.
// ServeOpenAPISpec, ServeOpenAPISpecJSON and ServeDocs are the variants that
// publish none of these.
type OpenAPI struct {
	Monetization    func() bool
	RealtimePreview func() bool
	Hidden          func() (key string, hide func(path string) bool)
}

func (o OpenAPI) visibility() Visibility {
	return Visibility{
		Monetization:    o.Monetization != nil && o.Monetization(),
		RealtimePreview: o.RealtimePreview != nil && o.RealtimePreview(),
	}
}

// servedSpec is one served variant of the spec.
type servedSpec struct {
	yaml, json []byte
	sha        string
}

// maxServedSpecs bounds the variants kept; flags change rarely, so a full
// cache is simply dropped.
const maxServedSpecs = 16

var servedSpecs struct {
	sync.Mutex
	byKey map[string]*servedSpec
}

func (o OpenAPI) spec() *servedSpec {
	v := o.visibility()
	var key string
	var hide func(string) bool
	if o.Hidden != nil {
		key, hide = o.Hidden()
	}
	if hide == nil {
		return &servedSpec{yaml: PublicOpenAPIYAMLFor(v), json: openAPIJSONBytesFor(v), sha: openAPIJSONSHA256For(v)}
	}
	cacheKey := fmt.Sprintf("%d\x00%s", v.index(), key)
	servedSpecs.Lock()
	defer servedSpecs.Unlock()
	if spec, ok := servedSpecs.byKey[cacheKey]; ok {
		return spec
	}
	if servedSpecs.byKey == nil || len(servedSpecs.byKey) >= maxServedSpecs {
		servedSpecs.byKey = map[string]*servedSpec{}
	}
	spec := &servedSpec{yaml: FilterSpec(openapiYAML, hide, v)}
	spec.json = mustMarshalJSON(spec.yaml)
	sum := sha256.Sum256(spec.json)
	spec.sha = hex.EncodeToString(sum[:])
	servedSpecs.byKey[cacheKey] = spec
	return spec
}

// ServeYAML handles GET /v1/openapi.yaml like ServeOpenAPISpec.
func (o OpenAPI) ServeYAML(w http.ResponseWriter, _ *http.Request) {
	writeOpenAPIYAML(w, o.spec().yaml)
}

// ServeJSON handles GET /v1/openapi.json like ServeOpenAPISpecJSON.
func (o OpenAPI) ServeJSON(w http.ResponseWriter, _ *http.Request) {
	writeOpenAPIJSON(w, o.spec().json)
}

// ServeDocs handles the API reference like the package-level ServeDocs.
func (o OpenAPI) ServeDocs(w http.ResponseWriter, r *http.Request) {
	serveDocs(w, r, o.spec().sha)
}

// ServeOpenAPISpec handles GET /v1/openapi.yaml. Anonymous; emits
// application/yaml with a short Cache-Control so SDK codegen caches
// don't pin a stale spec. Serves PublicOpenAPIYAML, which omits
// operator-only preview routes.
func ServeOpenAPISpec(w http.ResponseWriter, _ *http.Request) {
	writeOpenAPIYAML(w, PublicOpenAPIYAML())
}

func writeOpenAPIYAML(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// ServeOpenAPISpecJSON handles GET /v1/openapi.json. Anonymous; serves
// JSON bytes computed once on first use. SDK generators
// (`openapi-generator`, `oapi-codegen`) prefer JSON, and the endpoint
// is amplifiable, so caching the body matters.
//
// The JSON response is deterministic for a given spec — `yaml.v3`
// decodes into `map[string]any` / `[]any`, which json.Marshal renders
// with sorted keys (Go spec). Equivalent specs always produce
// equivalent JSON. See openapi_handler_test.go for the locked-in
// round-trip property.
func ServeOpenAPISpecJSON(w http.ResponseWriter, _ *http.Request) {
	writeOpenAPIJSON(w, openAPIJSONBytes())
}

func writeOpenAPIJSON(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// ServeDocs handles the anonymous human-readable API reference. Swagger UI is
// loaded from a pinned, SRI-protected CDN asset and renders the same JSON bytes
// served by ServeOpenAPISpecJSON. Authorization is intentionally in-memory in
// Swagger UI (persistAuthorization=false); the server never receives or logs
// a token from this page.
func ServeDocs(w http.ResponseWriter, r *http.Request) {
	serveDocs(w, r, OpenAPIJSONSHA256())
}

func serveDocs(w http.ResponseWriter, r *http.Request, checksum string) {
	nonce := httpsec.NonceFromContext(r.Context())
	inlineScript := `window.addEventListener("load", function () {
  window.ui = SwaggerUIBundle({
    url: "/v1/openapi.json",
    dom_id: "#swagger-ui",
    deepLinking: true,
    displayRequestDuration: true,
    persistAuthorization: false,
    tryItOutEnabled: false
  });
});`

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta name="gregale-openapi-sha256" content="%s">
  <meta name="gregale-swagger-ui-version" content="%s">
  <title>Gregale API reference</title>
  <link rel="stylesheet" href="%s"
    integrity="%s" crossorigin="anonymous">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="%s"
    integrity="%s" crossorigin="anonymous" defer></script>
  <script%s>%s</script>
</body>
</html>
`, checksum, swaggerUIDistVersion, swaggerUICSSPath, swaggerUICSSSRI, swaggerUIBundlePath, swaggerUIBundleSRI, nonceAttribute(nonce), inlineScript)
}

func nonceAttribute(nonce string) string {
	if nonce == "" {
		return ""
	}
	return ` nonce="` + nonce + `"`
}
