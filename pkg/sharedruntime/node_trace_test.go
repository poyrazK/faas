package sharedruntime

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

const testTraceScript = "// trace\n"

func nodePlainPlan(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/railpack-0.38.0-node-plain.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// ADR-20261130205742: the build step ends by tracing the start and release
// commands, and the trace never fails the build.
func TestStampNodeTrace(t *testing.T) {
	plan := nodePlainPlan(t)
	// Railpack plans no build commands for an app without a build script.
	before, _ := buildStep(t, plan)["commands"].([]any)
	if len(before) != 0 {
		t.Fatalf("fixture build commands = %v, want none", before)
	}
	stampedNoBuild, err := StampNodeTrace(plan, nil, testTraceScript, "node server.js", "")
	if err != nil || len(buildStep(t, stampedNoBuild)["commands"].([]any)) != 3 {
		t.Fatalf("no build script: err %v, want the three trace commands", err)
	}
	// With a build script, the trace runs after it.
	var withBuild map[string]any
	if err := json.Unmarshal(plan, &withBuild); err != nil {
		t.Fatal(err)
	}
	for _, s := range withBuild["steps"].([]any) {
		if s := s.(map[string]any); s["name"] == "build" {
			s["commands"] = []any{map[string]any{"cmd": "npm run build"}}
		}
	}
	plan, _ = json.Marshal(withBuild)
	const buildCommands = 1
	stamped, err := StampNodeTrace(plan, []byte(`{"scripts":{"start":"node server.js"}}`), testTraceScript, "", "npx prisma migrate deploy")
	if err != nil {
		t.Fatal(err)
	}
	build := buildStep(t, stamped)
	commands := build["commands"].([]any)
	if len(commands) != buildCommands+3 || commands[0].(map[string]any)["cmd"] != "npm run build" {
		t.Fatalf("commands = %v, want the build, then script, input, trace", commands)
	}
	script, input, run := commands[1].(map[string]any), commands[2].(map[string]any), commands[3].(map[string]any)
	if script["name"] != nodeTraceScriptAsset || script["path"] != nodeTraceScriptPath ||
		input["name"] != nodeTraceCommandsAsset || input["path"] != nodeTraceCommandsPath {
		t.Fatalf("asset commands = %v, %v", script, input)
	}
	cmd, _ := run["cmd"].(string)
	if !strings.Contains(cmd, "node "+nodeTraceScriptPath+" "+nodeTraceCommandsPath+" || true") || !strings.Contains(cmd, "rm -f "+nodeTraceListPath) {
		t.Fatalf("trace command = %q", cmd)
	}
	assets := build["assets"].(map[string]any)
	if assets[nodeTraceScriptAsset] != testTraceScript {
		t.Fatal("bundle asset missing")
	}
	var in nodeTraceCommands
	if err := json.Unmarshal([]byte(assets[nodeTraceCommandsAsset].(string)), &in); err != nil {
		t.Fatal(err)
	}
	if strings.Join(in.Commands, "|") != "npm run start|npx prisma migrate deploy" || in.Out != nodeTraceListPath {
		t.Fatalf("trace input = %+v, want the planned start and the release", in)
	}
	// Stamping twice leaves the plan alone.
	if _, err := StampNodeTrace(stamped, nil, testTraceScript, "", ""); !errors.Is(err, ErrNoNodeTrace) {
		t.Fatalf("second stamp = %v", err)
	}
	// The app's own start command wins over Railpack's.
	stamped, err = StampNodeTrace(plan, nil, testTraceScript, " node dist/main.js ", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(buildStep(t, stamped)["assets"].(map[string]any)[nodeTraceCommandsAsset].(string)), &in); err != nil {
		t.Fatal(err)
	}
	if strings.Join(in.Commands, "|") != "node dist/main.js" {
		t.Fatalf("commands = %q", in.Commands)
	}
}

// Apps that already ship a traced or bundled tree, or start through Bun,
// are not traced.
func TestStampNodeTraceSkips(t *testing.T) {
	plan := nodePlainPlan(t)
	tests := []struct {
		name, pkg, start string
	}{
		{"next start", `{"scripts":{"start":"next start"},"dependencies":{"next":"^16.0.0"}}`, "npm start"},
		{"nitro output", `{}`, "node .output/server/index.mjs"},
		{"bun", `{}`, "bun run server.ts"},
		{"script reaches bun", `{"scripts":{"start":"bun server.ts"}}`, "npm start"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := StampNodeTrace(plan, []byte(tt.pkg), testTraceScript, tt.start, ""); !errors.Is(err, ErrNoNodeTrace) {
				t.Fatalf("err = %v, want ErrNoNodeTrace", err)
			}
		})
	}
	if _, err := StampNodeTrace([]byte(`{"deploy":{"startCommand":"node a.js"},"steps":[{"name":"install"}]}`), nil, testTraceScript, "", ""); !errors.Is(err, ErrNoNodeTrace) {
		t.Fatalf("no build step = %v", err)
	}
	if _, err := StampNodeTrace([]byte(`{"deploy":{},"steps":[]}`), nil, testTraceScript, "", ""); !errors.Is(err, ErrNoNodeTrace) {
		t.Fatalf("no start = %v", err)
	}
}

func TestCommandLine(t *testing.T) {
	tests := []struct {
		argv []string
		want string
	}{
		{[]string{"/bin/sh", "-c", " npx prisma migrate deploy "}, "npx prisma migrate deploy"},
		{[]string{"bash", "-c", "npm run migrate"}, "npm run migrate"},
		{[]string{"node", "scripts/migrate.js"}, "node scripts/migrate.js"},
		{nil, ""},
	}
	for _, tt := range tests {
		if got := CommandLine(tt.argv); got != tt.want {
			t.Errorf("CommandLine(%q) = %q, want %q", tt.argv, got, tt.want)
		}
	}
}

func TestParseNodeTrace(t *testing.T) {
	good := `{"version":1,"commands":["npm run start"],"keep":["node_modules/a/index.js","node_modules/@img/sharp-linux-x64/"]}`
	trace, err := ParseNodeTrace([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if !trace.Covers([]string{"npm run start"}) || trace.Covers([]string{"npm run start", "npx prisma migrate deploy"}) || trace.Covers([]string{"node a.js"}) {
		t.Fatal("Covers must match the traced commands exactly")
	}
	for _, bad := range []string{
		`{"version":2,"commands":["a"],"keep":[]}`,
		`{"version":1,"commands":[],"keep":[]}`,
		`{"version":1,"commands":["a"],"keep":["src/index.js"]}`,
		`{"version":1,"commands":["a"],"keep":["node_modules/../etc/passwd"]}`,
		`{"version":1,"commands":["a"],"keep":["node_modules/a//b"]}`,
		`not json`,
	} {
		if _, err := ParseNodeTrace([]byte(bad)); err == nil {
			t.Errorf("ParseNodeTrace(%s) = nil error", bad)
		}
	}
}

func TestNodeTraceKeeper(t *testing.T) {
	keep := NodeTrace{Commands: []string{"a"}, Keep: []string{
		"node_modules/express/index.js",
		"node_modules/express/package.json",
		"node_modules/@img/sharp-linux-x64/",
	}}.Keeper()
	for name, want := range map[string]bool{
		"app":           true,
		"app/server.js": true,
		"app/prisma/migrations/001/migration.sql":   true,
		"app/node_modules":                          true,
		"app/node_modules/express":                  true,
		"app/node_modules/express/index.js":         true,
		"app/node_modules/express/package.json":     true,
		"app/node_modules/express/lib/router.js":    false,
		"app/node_modules/typescript/lib/tsc.js":    false,
		"app/node_modules/typescript":               false,
		"app/node_modules/@img":                     true,
		"app/node_modules/@img/sharp-linux-x64":     true,
		"app/node_modules/@img/sharp-linux-x64/lib": true,
		"app/node_modules/@img/sharp-linuxmusl-x64": false,
		"app/node_modules/.bin":                     true,
		"app/node_modules/.bin/prisma":              true,
		NodeTraceList:                               false,
	} {
		if got := keep(name); got != want {
			t.Errorf("keep(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestStampNodeTraceNeedsScript(t *testing.T) {
	if _, err := StampNodeTrace(nodePlainPlan(t), nil, "", "node a.js", ""); !errors.Is(err, ErrNoNodeTrace) {
		t.Fatalf("no script = %v, want ErrNoNodeTrace", err)
	}
}
