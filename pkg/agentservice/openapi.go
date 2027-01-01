package agentservice

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/routepolicy"
)

const (
	documentMaxDepth = 64
	documentMaxNodes = 200_000
)

var (
	placeholder   = regexp.MustCompile(`\{([^{}]*)\}`)
	notActionName = regexp.MustCompile(`[^a-zA-Z0-9_]+`)
	methods       = []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}
)

// openAPI is an OpenAPI file being read.
type openAPI struct {
	root map[string]any
	out  *Service
}

// readOpenAPI lists the operations of an API. at is where its file was found.
func readOpenAPI(document []byte, at *url.URL, server string) (*Service, error) {
	root, err := decode(document)
	if err != nil {
		return nil, err
	}
	if version, _ := root["openapi"].(string); !strings.HasPrefix(version, "3.") {
		if root["swagger"] != nil {
			return nil, errors.New("this is a Swagger 2.0 file; convert it to OpenAPI 3 first, for example with https://converter.swagger.io")
		}
		return nil, errors.New("this is not an OpenAPI 3 file")
	}
	base, err := serverURL(root, at, server)
	if err != nil {
		return nil, err
	}
	d := &openAPI{root: root, out: &Service{Kind: api.WebAgentServiceOpenAPI, URL: base}}
	info, _ := root["info"].(map[string]any)
	title, _ := info["title"].(string)
	d.out.Title = line(title, titleMaxChars)
	paths, _ := root["paths"].(map[string]any)
	taken := map[string]bool{}
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		item, done, _, err := newSchemas(root).resolve(paths[path])
		done()
		if err != nil {
			d.out.skip(path, err)
			continue
		}
		for _, method := range methods {
			op, ok := item[strings.ToLower(method)].(map[string]any)
			if !ok {
				continue
			}
			name := actionName(op, method, path)
			for base, n := name, 2; taken[name]; n++ {
				name = fmt.Sprintf("%s_%d", base, n)
			}
			taken[name] = true
			if err := d.operation(name, method, path, item, op); err != nil {
				d.out.skip(name, err)
			}
		}
	}
	return d.out, nil
}

// decode reads JSON or YAML.
func decode(document []byte) (map[string]any, error) {
	if len(document) > api.WebAgentServiceDocumentMaxBytes {
		return nil, fmt.Errorf("the OpenAPI file is larger than %d bytes", api.WebAgentServiceDocumentMaxBytes)
	}
	var root map[string]any
	if bytes.HasPrefix(bytes.TrimSpace(document), []byte("{")) && json.Unmarshal(document, &root) == nil {
		return root, nil
	}
	var node yaml.Node
	if err := yaml.Unmarshal(document, &node); err != nil || len(node.Content) != 1 {
		return nil, errors.New("the OpenAPI file is neither JSON nor YAML")
	}
	left := documentMaxNodes
	value, err := plain(node.Content[0], 0, &left)
	if err != nil {
		return nil, err
	}
	if root, _ = value.(map[string]any); root == nil {
		return nil, errors.New("this is not an OpenAPI 3 file")
	}
	return root, nil
}

// plain turns YAML into what JSON would give. Names such as 200 become text.
func plain(node *yaml.Node, depth int, left *int) (any, error) {
	if *left--; *left < 0 || depth > documentMaxDepth {
		return nil, errors.New("the OpenAPI file is too large or too deep")
	}
	switch node.Kind {
	case yaml.AliasNode:
		return plain(node.Alias, depth+1, left)
	case yaml.MappingNode:
		out := make(map[string]any, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			value, err := plain(node.Content[i+1], depth+1, left)
			if err != nil {
				return nil, err
			}
			out[node.Content[i].Value] = value
		}
		return out, nil
	case yaml.SequenceNode:
		out := make([]any, 0, len(node.Content))
		for _, child := range node.Content {
			value, err := plain(child, depth+1, left)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		return out, nil
	}
	if node.Tag == "!!timestamp" {
		return node.Value, nil
	}
	var value any
	if err := node.Decode(&value); err != nil {
		return node.Value, nil //nolint:nilerr // text that only looks like something else
	}
	if _, err := json.Marshal(value); err != nil { // .nan and .inf
		return node.Value, nil //nolint:nilerr // as above
	}
	return value, nil
}

// serverURL is the address the operations' paths follow.
func serverURL(root map[string]any, at *url.URL, server string) (string, error) {
	if server == "" {
		servers, _ := root["servers"].([]any)
		first := map[string]any{}
		if len(servers) > 0 {
			first, _ = servers[0].(map[string]any)
		}
		server, _ = first["url"].(string)
		variables, _ := first["variables"].(map[string]any)
		server = placeholder.ReplaceAllStringFunc(server, func(name string) string {
			variable, _ := variables[strings.Trim(name, "{}")].(map[string]any)
			value, _ := variable["default"].(string)
			return value
		})
		if relative, err := url.Parse(server); err == nil && !relative.IsAbs() {
			if at == nil {
				return "", errors.New("the file does not say where the API is; name its address as the server")
			}
			server = (&url.URL{Scheme: at.Scheme, Host: at.Host, Path: at.Path}).ResolveReference(&url.URL{Path: relative.Path}).String()
			if relative.Path == "" {
				server = at.Scheme + "://" + at.Host
			}
		}
	}
	u, err := Address(server)
	if err != nil {
		return "", fmt.Errorf("the API's address: %w", err)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func actionName(op map[string]any, method, path string) string {
	id, _ := op["operationId"].(string)
	if id == "" {
		id = strings.ToLower(method) + path
	}
	return cut(strings.Trim(notActionName.ReplaceAllString(id, "_"), "_"), titleMaxChars)
}

func (d *openAPI) operation(name, method, path string, item, op map[string]any) error {
	if op["deprecated"] == true {
		return errors.New("it is deprecated")
	}
	needsKey, err := d.needsKey(op)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(path, "/") || !routepolicy.CanonicalPath(placeholder.ReplaceAllString(path, "x")) {
		return errors.New("its path cannot be used")
	}
	summary, _ := op["summary"].(string)
	description, _ := op["description"].(string)
	if description == "" {
		description = summary
	}
	action := Action{WebAgentServiceActionOffer: api.WebAgentServiceActionOffer{Name: name, Title: line(summary, titleMaxChars), Description: prose(description, api.WebAgentServiceTextMaxChars),
		ReadOnly: method == http.MethodGet, Method: method, Path: path}}
	s := newSchemas(d.root)
	properties, required := map[string]any{}, []string{}
	parameters, err := d.parameters(s, item, op)
	if err != nil {
		return err
	}
	for _, p := range parameters {
		if properties[p.name] != nil {
			return fmt.Errorf("it takes %s twice", p.name)
		}
		properties[p.name] = p.schema
		if p.required {
			required = append(required, p.name)
		}
		if p.in == "query" {
			action.Query = append(action.Query, p.name)
		}
	}
	for _, match := range placeholder.FindAllStringSubmatch(path, -1) {
		if !slices.Contains(required, match[1]) || slices.Contains(action.Query, match[1]) {
			return fmt.Errorf("the file does not say what {%s} in its path is", line(match[1], titleMaxChars))
		}
	}
	if err := d.body(s, op, properties, &required); err != nil {
		return err
	}
	if needsKey {
		d.out.NeedsKey = true
	}
	schema := map[string]any{"type": "object", "properties": properties}
	setRequired(schema, required)
	d.out.add(action, schema)
	return nil
}

type parameter struct {
	name, in string
	required bool
	schema   map[string]any
}

// parameters are what goes into the path and the query. The operation's own
// replace those of its path.
func (d *openAPI) parameters(s *schemas, item, op map[string]any) ([]parameter, error) {
	var out []parameter
	for _, list := range []any{item["parameters"], op["parameters"]} {
		values, _ := list.([]any)
		for _, value := range values {
			in, done, _, err := s.resolve(value)
			done()
			if err != nil {
				return nil, err
			}
			p, use, err := readParameter(s, in)
			if err != nil {
				return nil, err
			}
			out = slices.DeleteFunc(out, func(other parameter) bool { return other.name == p.name && other.in == p.in })
			if use {
				out = append(out, p)
			}
		}
	}
	return out, nil
}

// readParameter leaves out what a visitor's agent cannot send, unless the
// operation needs it.
func readParameter(s *schemas, in map[string]any) (p parameter, use bool, err error) {
	p.name, _ = in["name"].(string)
	p.in, _ = in["in"].(string)
	p.required = in["required"] == true || p.in == "path"
	no := func(why string) (parameter, bool, error) {
		if p.required {
			return p, false, fmt.Errorf("it needs %s, %s", line(p.name, titleMaxChars), why)
		}
		return p, false, nil
	}
	switch {
	case p.in != "path" && p.in != "query":
		return no("which goes into a header or a cookie")
	case !propertyName.MatchString(p.name) || p.name == "body":
		return no("a name that cannot be used")
	}
	if p.schema, err = s.schema(in["schema"], 1); err != nil {
		return p, false, err
	}
	kind, _ := p.schema["type"].(string)
	style, _ := in["style"].(string)
	listed := kind == "array" && (p.in == "path" || in["explode"] == false || style != "" && style != "form")
	if kind == "object" && in["content"] == nil || listed {
		return no("which is sent in a form that cannot be used")
	}
	if text, _ := in["description"].(string); text != "" {
		p.schema["description"] = prose(text, propertyTextMaxChars)
	}
	return p, true, nil
}

// body is what the operation takes as JSON.
func (d *openAPI) body(s *schemas, op, properties map[string]any, required *[]string) error {
	in, done, _, err := s.resolve(op["requestBody"])
	done()
	if err != nil || in == nil {
		return err
	}
	content, _ := in["content"].(map[string]any)
	for _, kind := range slices.Sorted(maps.Keys(content)) {
		if name, _, _ := strings.Cut(strings.ToLower(kind), ";"); name != "application/json" && name != "*/*" && !strings.HasSuffix(name, "+json") {
			continue
		}
		media, _ := content[kind].(map[string]any)
		schema, err := s.schema(media["schema"], 1)
		if err != nil {
			return err
		}
		properties["body"] = schema
		if in["required"] == true {
			*required = append(*required, "body")
		}
		return nil
	}
	if in["required"] == true {
		return errors.New("it takes no JSON")
	}
	return nil
}

// needsKey reports whether an operation needs a key. The gateway sends one in
// the Authorization header only.
func (d *openAPI) needsKey(op map[string]any) (bool, error) {
	security, set := op["security"].([]any)
	if !set {
		security, _ = d.root["security"].([]any)
	}
	if len(security) == 0 {
		return false, nil
	}
	components, _ := d.root["components"].(map[string]any)
	schemes, _ := components["securitySchemes"].(map[string]any)
	usable := false
	for _, option := range security {
		needs, _ := option.(map[string]any)
		if len(needs) == 0 {
			return false, nil
		}
		ok := true
		for name := range needs {
			scheme, done, _, err := newSchemas(d.root).resolve(schemes[name])
			done()
			ok = ok && err == nil && inAuthorization(scheme)
		}
		usable = usable || ok
	}
	if !usable {
		return false, errors.New("its key does not go into the Authorization header")
	}
	return true, nil
}

func inAuthorization(scheme map[string]any) bool {
	switch scheme["type"] {
	case "http", "oauth2", "openIdConnect":
		return true
	case "apiKey":
		name, _ := scheme["name"].(string)
		return scheme["in"] == "header" && strings.EqualFold(name, "Authorization")
	}
	return false
}
