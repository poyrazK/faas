// Package sandboxtool holds the pure rules of sandbox tools
// (ADR-20261218142233): which publish requests are valid, the command a
// call runs in the guest, and how a call's output becomes its result. It
// touches no store and no network, so apid's handler and worker and the CLI
// share it.
package sandboxtool

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/jsonschemautil"
)

// FieldError names the request field a publish refuses and why.
type FieldError struct {
	Field  string
	Reason string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Reason }

func fieldErr(field, format string, args ...any) error {
	return &FieldError{Field: field, Reason: fmt.Sprintf(format, args...)}
}

// Limits of one publish that are not per plan.
const (
	commandArgsMax   = 64
	commandArgMax    = 4096
	commandBytesMax  = 16 << 10
	descriptionMax   = 4096
	entrypointMax    = 256
	exampleNameMax   = 64
	schemaDocumentID = "mem://gregale/sandbox-tool/"
)

// interpreters maps an entrypoint's extension to the program that runs it.
var interpreters = map[string]string{
	".py": "python3", ".js": "node", ".mjs": "node", ".cjs": "node", ".ts": "bun", ".sh": "sh",
}

// EntrypointCommand is the argv that runs entrypoint, a file under
// /workspace, by its extension.
func EntrypointCommand(entrypoint string) ([]string, error) {
	if entrypoint == "" || len(entrypoint) > entrypointMax || strings.ContainsAny(entrypoint, "\x00\n\r") {
		return nil, fieldErr("entrypoint", "must be a file path under /workspace of at most %d bytes", entrypointMax)
	}
	rel := strings.TrimPrefix(entrypoint, "/workspace/")
	if path.IsAbs(rel) || rel != path.Clean(rel) || rel == "." || strings.HasPrefix(rel, "../") || rel == ".." {
		return nil, fieldErr("entrypoint", "must be a file path under /workspace, such as analyze.py")
	}
	prog, ok := interpreters[strings.ToLower(path.Ext(rel))]
	if !ok {
		return nil, fieldErr("entrypoint", "has no known interpreter (.py, .js, .mjs, .cjs, .ts, .sh); give command instead")
	}
	return []string{prog, rel}, nil
}

// Publish is a validated publish request: the command resolved and the
// timeout defaulted.
type Publish struct {
	Command    []string
	TimeoutSec int
}

// ValidatePublish checks req against the plan's exec timeout maxTimeoutSec
// and returns the command and timeout to record.
func ValidatePublish(req api.PublishSandboxToolRequest, maxTimeoutSec int) (Publish, error) {
	var out Publish
	if !api.ValidSandboxToolName(req.Name) {
		return out, fieldErr("name", "must start with a lowercase letter and hold 1-63 lowercase letters, digits, '-' or '_'")
	}
	if req.SandboxID == "" {
		return out, fieldErr("sandbox_id", "is required")
	}
	var err error
	switch {
	case len(req.Command) > 0 && req.Entrypoint != "":
		return out, fieldErr("command", "give command or entrypoint, not both")
	case req.Entrypoint != "":
		out.Command, err = EntrypointCommand(req.Entrypoint)
	case len(req.Command) > 0:
		out.Command, err = validCommand(req.Command)
	default:
		return out, fieldErr("entrypoint", "give an entrypoint (such as analyze.py) or a command")
	}
	if err != nil {
		return out, err
	}
	if n := utf8.RuneCountInString(req.Description); strings.TrimSpace(req.Description) == "" || n > descriptionMax || !utf8.ValidString(req.Description) {
		return out, fieldErr("description", "must be 1-%d characters: it is what other agents read to choose the tool", descriptionMax)
	}
	in, err := CompileSchema("input_schema", req.InputSchema, true)
	if err != nil {
		return out, err
	}
	if HasSchema(req.OutputSchema) {
		if _, err := CompileSchema("output_schema", req.OutputSchema, true); err != nil {
			return out, err
		}
	}
	if err := validExamples(in, req.Examples); err != nil {
		return out, err
	}
	planMax := maxTimeoutSec
	maxTimeoutSec = api.SandboxToolTimeoutMaxSec(planMax, len(req.Examples))
	switch {
	case planMax <= 0:
		return out, fieldErr("timeout_sec", "sandbox commands are unavailable on this plan")
	case req.TimeoutSec < 0 || req.TimeoutSec > planMax:
		return out, fieldErr("timeout_sec", "must be 1-%d seconds on this plan", planMax)
	case req.TimeoutSec > maxTimeoutSec:
		return out, fieldErr("timeout_sec", "must be 1-%d seconds with %d examples: each example runs at publish, which must end within %d seconds",
			maxTimeoutSec, len(req.Examples), api.SandboxToolPublishSec)
	case req.TimeoutSec == 0:
		out.TimeoutSec = min(api.SandboxToolTimeoutDefaultSec, maxTimeoutSec)
	default:
		out.TimeoutSec = req.TimeoutSec
	}
	return out, nil
}

// HasSchema reports whether raw holds a schema rather than nothing or null.
func HasSchema(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && !bytes.Equal(t, []byte("null"))
}

func validCommand(cmd []string) ([]string, error) {
	if len(cmd) > commandArgsMax {
		return nil, fieldErr("command", "has more than %d arguments", commandArgsMax)
	}
	total := 0
	for _, arg := range cmd {
		total += len(arg)
		if len(arg) > commandArgMax || strings.ContainsRune(arg, 0) || !utf8.ValidString(arg) {
			return nil, fieldErr("command", "arguments must be valid text of at most %d bytes", commandArgMax)
		}
	}
	if cmd[0] == "" || total > commandBytesMax {
		return nil, fieldErr("command", "must name a program and hold at most %d bytes", commandBytesMax)
	}
	return cmd, nil
}

func validExamples(in *jsonschema.Schema, examples []api.SandboxToolExample) error {
	if len(examples) == 0 || len(examples) > api.SandboxToolExamplesMax {
		return fieldErr("examples", "give 1-%d examples: publishing runs each one before the version is ready", api.SandboxToolExamplesMax)
	}
	seen := map[string]bool{}
	for i, ex := range examples {
		field := fmt.Sprintf("examples[%d]", i)
		if ex.Name == "" || len(ex.Name) > exampleNameMax || seen[ex.Name] || !utf8.ValidString(ex.Name) {
			return fieldErr(field+".name", "must be a unique name of 1-%d bytes", exampleNameMax)
		}
		seen[ex.Name] = true
		if len(ex.Input) > api.SandboxToolInputMaxBytes {
			return fieldErr(field+".input", "is larger than %d bytes", api.SandboxToolInputMaxBytes)
		}
		if err := ValidateInstance(in, ex.Input); err != nil {
			return fieldErr(field+".input", "does not match input_schema: %v", err)
		}
	}
	return nil
}

// CompileSchema compiles raw as a JSON Schema (2020-12 unless it says
// otherwise) that refers to nothing outside itself. object requires its
// root to describe a JSON object, as an MCP tool's schemas must.
func CompileSchema(field string, raw json.RawMessage, object bool) (*jsonschema.Schema, error) {
	if len(raw) == 0 {
		return nil, fieldErr(field, "is required")
	}
	if len(raw) > api.SandboxToolSchemaMaxBytes {
		return nil, fieldErr(field, "is larger than %d bytes", api.SandboxToolSchemaMaxBytes)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fieldErr(field, "is not JSON")
	}
	root, ok := doc.(map[string]any)
	if !ok {
		return nil, fieldErr(field, "must be a JSON Schema object")
	}
	if object && root["type"] != "object" {
		return nil, fieldErr(field, `must have "type": "object" at its root`)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(noLoader{})
	url := schemaDocumentID + field
	if err := c.AddResource(url, doc); err != nil {
		return nil, fieldErr(field, "is not a valid JSON Schema: %v", err)
	}
	sch, err := c.Compile(url)
	if err != nil {
		return nil, fieldErr(field, "is not a valid JSON Schema: %v", err)
	}
	return sch, nil
}

// noLoader refuses every $ref outside the schema itself: a schema never
// makes apid read a file or fetch a URL.
type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("references outside the schema are not allowed (%s)", url)
}

// ValidateInstance checks raw against sch and names the first failing
// location.
func ValidateInstance(sch *jsonschema.Schema, raw json.RawMessage) error {
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return errors.New("is not JSON")
	}
	if !utf8.Valid(raw) {
		return errors.New("is not valid UTF-8")
	}
	if err := storable(inst); err != nil {
		return err
	}
	err = sch.Validate(inst)
	var verr *jsonschema.ValidationError
	if errors.As(err, &verr) {
		leaf := verr
		for len(leaf.Causes) > 0 {
			leaf = leaf.Causes[0]
		}
		at := jsonschemautil.JoinInstanceLocation(leaf.InstanceLocation)
		if at == "" {
			at = "/"
		}
		return fmt.Errorf("at %s: %s", at, leaf.ErrorKind.LocalizedString(jsonschemautil.DefaultPrinter))
	}
	return err
}

// Storable reports why raw, valid JSON, cannot be kept: Postgres jsonb
// refuses invalid UTF-8 and a NUL (\u0000) in any string or key, so a call
// input, example or result holding one could never be saved.
func Storable(raw []byte) error {
	if !utf8.Valid(raw) {
		return errors.New("is not valid UTF-8")
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return errors.New("is not JSON")
	}
	return storable(inst)
}

func storable(v any) error {
	switch v := v.(type) {
	case string:
		if strings.ContainsRune(v, 0) {
			return errors.New("holds a NUL character (\\u0000), which cannot be stored")
		}
	case []any:
		for _, e := range v {
			if err := storable(e); err != nil {
				return err
			}
		}
	case map[string]any:
		for k, e := range v {
			if err := storable(k); err != nil {
				return err
			}
			if err := storable(e); err != nil {
				return err
			}
		}
	}
	return nil
}

// wrapper runs a version's command in /workspace with the call's input on
// stdin. It saves stdin to input.json first, so the command may read either,
// keeps the command's stdout in a file, and prints output.json when the
// command wrote one, else that stdout: the call's stdout is its result. It
// empties the files directory first: what the publisher left there is in
// the checkpoint and must never come back as a call's files.
const wrapper = `set -u
d=` + api.SandboxToolIODir + `
mkdir -p "$d" && rm -rf "$d/output.json" "$d/stdout" "` + api.SandboxToolFilesDir + `" && cat >"$d/input.json" || exit 125
cd /workspace || exit 125
"$@" <"$d/input.json" >"$d/stdout"
rc=$?
if [ -f "$d/output.json" ]; then cat "$d/output.json"; else cat "$d/stdout"; fi
exit $rc`

// CallArgv is the argv the guest runs for one call of command: the
// wrapper with command as its arguments.
func CallArgv(command []string) []string {
	return append([]string{"/bin/sh", "-c", wrapper, "gregale-tool"}, command...)
}

// Result reads a finished call's stdout as its result: one JSON object,
// matching out when the version has an output schema.
func Result(out *jsonschema.Schema, stdout []byte) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return nil, errors.New("the command printed no result: print one JSON object, or write it to " + api.SandboxToolOutputPath)
	}
	if len(trimmed) > api.SandboxToolOutputMaxBytes {
		return nil, fmt.Errorf("the result is larger than %d bytes", api.SandboxToolOutputMaxBytes)
	}
	var obj map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&obj); err != nil || obj == nil || dec.More() {
		return nil, errors.New("the result is not one JSON object")
	}
	if err := Storable(trimmed); err != nil {
		return nil, fmt.Errorf("the result %w", err)
	}
	if out != nil {
		if err := ValidateInstance(out, trimmed); err != nil {
			return nil, fmt.Errorf("the result does not match output_schema: %w", err)
		}
	}
	return json.RawMessage(trimmed), nil
}

// Tail is at most the last max bytes of b as valid UTF-8 without NUL
// bytes, so Postgres text and jsonb columns accept it. Invalid bytes become
// U+FFFD before the cut, so the replacement can never push it over max.
func Tail(b []byte, max int) string {
	if len(b) > 2*max {
		// Only the end is kept; a rune cut here is replaced, then dropped
		// by the boundary cut below.
		b = b[len(b)-2*max:]
	}
	s := strings.ReplaceAll(strings.ToValidUTF8(string(b), "\uFFFD"), "\x00", "")
	if len(s) <= max {
		return s
	}
	s = s[len(s)-max:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}
