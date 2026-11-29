package sharedruntime

import "testing"

// spec: §4.6
// ADR-20261129100000: only a start that runs the Nitro server, directly or
// through a package manager's start script, ships the Nitro output alone.
func TestNitroStart(t *testing.T) {
	script := func(start string) string { return `{"scripts":{"start":"` + start + `"}}` }
	tests := []struct {
		command, pkg string
		want         bool
	}{
		{"node .output/server/index.mjs", "", true},
		{"node ./.output/server/index.mjs", "", true},
		{"node /app/.output/server/index.mjs", "", true},
		{"npm start", script("node .output/server/index.mjs"), true},
		{"npm run start", script("node ./.output/server/index.mjs"), true},
		{"pnpm start", script("node .output/server/index.mjs"), true},
		{"yarn run start", script("node .output/server/index.mjs"), true},
		{"node .output/server/index.mjs --inspect", "", false},
		{"node --env-file=.env .output/server/index.mjs", "", false},
		{"nuxt start", "", false},
		{"npm start", script("nuxt preview"), false},
		{"npm start", script("node server.js"), false},
		{"npm run serve", script("node .output/server/index.mjs"), false},
		{"npm start", `{"scripts":{"start":"node .output/server/index.mjs","prestart":"node migrate.js"}}`, false},
		{"npm start", "{", false},
	}
	for _, tt := range tests {
		if got := NitroStart(tt.command, []byte(tt.pkg)); got != tt.want {
			t.Errorf("NitroStart(%q, %s) = %v, want %v", tt.command, tt.pkg, got, tt.want)
		}
	}
}

// ADR-20261129100000: only Node server presets run on the runner base.
func TestNitroNodeServer(t *testing.T) {
	for in, want := range map[string]bool{
		`{"preset":"node-server"}`:     true,
		`{"preset":"node_server"}`:     true,
		`{"preset":"node-cluster"}`:    true,
		`{"preset":"bun"}`:             false,
		`{"preset":"node-middleware"}`: false,
		`{"preset":"vercel"}`:          false,
		`{}`:                           false,
		``:                             false,
	} {
		if got := NitroNodeServer([]byte(in)); got != want {
			t.Errorf("NitroNodeServer(%s) = %v, want %v", in, got, want)
		}
	}
}
