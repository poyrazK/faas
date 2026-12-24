package gregalemanifest

import (
	"reflect"
	"strings"
	"testing"
)

func TestDevSandboxConfig(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      DevSandboxConfig
		err       string
	}{
		{name: "all keys", src: "command: npm install && npm run dev\nports: [3000, 9229]\nto: /workspace/app\npreset: codex\nram_mb: 2048\nnetwork: web\ndocker: true",
			want: DevSandboxConfig{Command: "npm install && npm run dev", Ports: []int{3000, 9229}, To: "/workspace/app", Preset: "codex", RAMMB: 2048, Network: "web", Docker: true}},
		{name: "a template", src: "template: base", want: DevSandboxConfig{Template: "base"}},
		{name: "unknown key", src: "port: 3000", err: "port"},
		{name: "bad port", src: "ports: [70000]", err: "70000 is not a port"},
		{name: "port twice", src: "ports: [80, 80]", err: "listed twice"},
		{name: "outside the workspace", src: "to: /workspaces", err: "inside /workspace"},
		{name: "preset and template", src: "preset: codex\ntemplate: base", err: "not both"},
		{name: "bad network", src: "network: all", err: "none, registries or web"},
		{name: "negative memory", src: "ram_mb: -1", err: "positive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "dev:\n  sandbox:\n    " + strings.ReplaceAll(tc.src, "\n", "\n    ") + "\n"
			m, err := ParseBytes([]byte(src))
			if err == nil {
				err = m.Dev.Validate()
			}
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("error %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || m.Dev == nil || m.Dev.Sandbox == nil || !reflect.DeepEqual(*m.Dev.Sandbox, tc.want) {
				t.Fatalf("%+v, %v; want %+v", m, err, tc.want)
			}
		})
	}
}
