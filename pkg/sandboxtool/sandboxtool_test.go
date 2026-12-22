package sandboxtool_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxtool"
)

const objSchema = `{"type":"object","properties":{"ticker":{"type":"string"}},"required":["ticker"]}`

func validReq() api.PublishSandboxToolRequest {
	return api.PublishSandboxToolRequest{SandboxID: "sb", Name: "analyze-report", Entrypoint: "analyze.py",
		Description: "Analyze a financial report", InputSchema: json.RawMessage(objSchema),
		Examples: []api.SandboxToolExample{{Name: "acme", Input: json.RawMessage(`{"ticker":"ACME"}`)}}}
}

func TestValidatePublish(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*api.PublishSandboxToolRequest)
		max    int
		field  string
		cmd    []string
		tmo    int
	}{
		{name: "entrypoint python", max: 300, cmd: []string{"python3", "analyze.py"}, tmo: 60},
		{name: "absolute workspace entrypoint", mutate: func(r *api.PublishSandboxToolRequest) { r.Entrypoint = "/workspace/src/run.mjs" },
			max: 300, cmd: []string{"node", "src/run.mjs"}, tmo: 60},
		{name: "default timeout capped by plan", max: 30, cmd: []string{"python3", "analyze.py"}, tmo: 30},
		{name: "explicit command and timeout", mutate: func(r *api.PublishSandboxToolRequest) {
			r.Entrypoint, r.Command, r.TimeoutSec = "", []string{"./bin/run", "--json"}, 120
		}, max: 300, cmd: []string{"./bin/run", "--json"}, tmo: 120},
		{name: "bad name", mutate: func(r *api.PublishSandboxToolRequest) { r.Name = "Analyze" }, max: 300, field: "name"},
		{name: "both command and entrypoint", mutate: func(r *api.PublishSandboxToolRequest) { r.Command = []string{"x"} }, max: 300, field: "command"},
		{name: "escaping entrypoint", mutate: func(r *api.PublishSandboxToolRequest) { r.Entrypoint = "../etc/x.py" }, max: 300, field: "entrypoint"},
		{name: "outside workspace", mutate: func(r *api.PublishSandboxToolRequest) { r.Entrypoint = "/etc/x.py" }, max: 300, field: "entrypoint"},
		{name: "unknown extension", mutate: func(r *api.PublishSandboxToolRequest) { r.Entrypoint = "run.rb" }, max: 300, field: "entrypoint"},
		{name: "no description", mutate: func(r *api.PublishSandboxToolRequest) { r.Description = " " }, max: 300, field: "description"},
		{name: "input schema not object", mutate: func(r *api.PublishSandboxToolRequest) { r.InputSchema = json.RawMessage(`{"type":"string"}`) },
			max: 300, field: "input_schema"},
		{name: "remote ref refused", mutate: func(r *api.PublishSandboxToolRequest) {
			r.InputSchema = json.RawMessage(`{"type":"object","properties":{"a":{"$ref":"https://example.com/s.json"}}}`)
		}, max: 300, field: "input_schema"},
		{name: "file ref refused", mutate: func(r *api.PublishSandboxToolRequest) {
			r.InputSchema = json.RawMessage(`{"type":"object","properties":{"a":{"$ref":"file:///etc/passwd"}}}`)
		}, max: 300, field: "input_schema"},
		{name: "bad output schema", mutate: func(r *api.PublishSandboxToolRequest) {
			r.OutputSchema = json.RawMessage(`{"type":"object","minProperties":"x"}`)
		},
			max: 300, field: "output_schema"},
		{name: "null output schema is none", mutate: func(r *api.PublishSandboxToolRequest) { r.OutputSchema = json.RawMessage(`null`) },
			max: 300, cmd: []string{"python3", "analyze.py"}, tmo: 60},
		{name: "no examples", mutate: func(r *api.PublishSandboxToolRequest) { r.Examples = nil }, max: 300, field: "examples"},
		{name: "example fails schema", mutate: func(r *api.PublishSandboxToolRequest) { r.Examples[0].Input = json.RawMessage(`{"ticker":1}`) },
			max: 300, field: "examples[0].input"},
		{name: "duplicate example names", mutate: func(r *api.PublishSandboxToolRequest) {
			r.Examples = append(r.Examples, r.Examples[0])
		}, max: 300, field: "examples[1].name"},
		{name: "timeout above plan", mutate: func(r *api.PublishSandboxToolRequest) { r.TimeoutSec = 301 }, max: 300, field: "timeout_sec"},
		{name: "no exec on plan", max: 0, field: "timeout_sec"},
		{name: "one example fits the publish window", mutate: func(r *api.PublishSandboxToolRequest) { r.TimeoutSec = 1140 },
			max: 3600, cmd: []string{"python3", "analyze.py"}, tmo: 1140},
		{name: "timeout past the publish window", mutate: func(r *api.PublishSandboxToolRequest) { r.TimeoutSec = 1141 },
			max: 3600, field: "timeout_sec"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := validReq()
			if tc.mutate != nil {
				tc.mutate(&req)
			}
			got, err := sandboxtool.ValidatePublish(req, tc.max)
			if tc.field != "" {
				var fe *sandboxtool.FieldError
				if !errors.As(err, &fe) || fe.Field != tc.field {
					t.Fatalf("err = %v, want field %s", err, tc.field)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(got.Command, " ") != strings.Join(tc.cmd, " ") || got.TimeoutSec != tc.tmo {
				t.Fatalf("got %+v, want %v %d", got, tc.cmd, tc.tmo)
			}
		})
	}
}

func TestResult(t *testing.T) {
	t.Parallel()
	out, err := sandboxtool.CompileSchema("output_schema", json.RawMessage(`{"type":"object","required":["score"]}`), true)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		schema bool
		stdout string
		ok     bool
	}{
		{name: "object", stdout: "{\"score\":1}\n", ok: true},
		{name: "object with schema", schema: true, stdout: `{"score":1}`, ok: true},
		{name: "schema mismatch", schema: true, stdout: `{"other":1}`},
		{name: "empty", stdout: "  \n"},
		{name: "array", stdout: `[1]`},
		{name: "two objects", stdout: `{"a":1} {"b":2}`},
		{name: "text", stdout: "done"},
		// Postgres jsonb refuses a NUL and invalid UTF-8: such a result
		// could never be saved.
		{name: "NUL escape", stdout: `{"s":"a\u0000b"}`},
		{name: "NUL in key", stdout: `{"a\u0000":1}`},
		{name: "escaped backslash then u0000", stdout: `{"s":"a\\u0000b"}`, ok: true},
		{name: "invalid UTF-8", stdout: "{\"s\":\"\xff\"}"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sch := out
			if !tc.schema {
				sch = nil
			}
			_, err := sandboxtool.Result(sch, []byte(tc.stdout))
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v, want ok %v", err, tc.ok)
			}
		})
	}
}

func TestTail(t *testing.T) {
	t.Parallel()
	if got := sandboxtool.Tail([]byte("héllo"), 4); got != "llo" {
		t.Fatalf("Tail = %q", got)
	}
	if got := sandboxtool.Tail([]byte("ok"), 4); got != "ok" {
		t.Fatalf("Tail = %q", got)
	}
	// Invalid bytes widen to a 3-byte U+FFFD and NULs are refused by
	// Postgres text and jsonb: the tail stays within max, valid and NUL-free.
	binary := bytes.Repeat([]byte{0xff, 0x00}, 4096)
	got := sandboxtool.Tail(binary, 4096)
	if len(got) > 4096 || !utf8.ValidString(got) || strings.ContainsRune(got, 0) {
		t.Fatalf("Tail of binary = %d bytes, valid %v, has NUL %v", len(got), utf8.ValidString(got), strings.ContainsRune(got, 0))
	}
	if got := sandboxtool.Tail([]byte("a\x00b\xffc"), 16); got != "ab\uFFFDc" {
		t.Fatalf("Tail = %q", got)
	}
}

// TestCallArgvWrapper runs the guest wrapper with a real shell: stdin
// reaches the command and input.json, and output.json wins over stdout.
func TestCallArgvWrapper(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("needs /bin/sh")
	}
	argv := sandboxtool.CallArgv([]string{"sh", "-c", `cat; echo; printf '{"from":"file"}' > "$GREGALE_TEST_OUT"`})
	work := t.TempDir()
	io := filepath.Join(work, "io")
	script := strings.ReplaceAll(strings.ReplaceAll(argv[2], api.SandboxToolIODir, io), "cd /workspace", "cd "+work)
	run := func(cmd []string, env string) string {
		c := exec.Command(argv[0], append([]string{argv[1], script, argv[3]}, cmd...)...)
		c.Stdin = strings.NewReader(`{"ticker":"ACME"}`)
		c.Env = append(os.Environ(), "GREGALE_TEST_OUT="+env)
		out, err := c.Output()
		if err != nil {
			t.Fatalf("wrapper: %v", err)
		}
		return string(out)
	}
	if got := run([]string{"cat"}, "/dev/null"); got != `{"ticker":"ACME"}` {
		t.Fatalf("stdout result = %q", got)
	}
	if got := run(argv[4:], filepath.Join(io, "output.json")); got != `{"from":"file"}` {
		t.Fatalf("output.json result = %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(io, "input.json")); string(b) != `{"ticker":"ACME"}` {
		t.Fatalf("input.json = %q", b)
	}
	// Files the publisher left are in the checkpoint: a call starts without them.
	stale := filepath.Join(io, "out", "report.csv")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	run([]string{"cat"}, "/dev/null")
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("the publisher's file survived into a call: %v", err)
	}
}
