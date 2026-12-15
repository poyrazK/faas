package preflight

import (
	"testing"
	"testing/fstest"
)

func TestAssess_NodeEntryThatOnlyExports(t *testing.T) {
	const expressIndex = "'use strict';\n\nmodule.exports = require('./lib/express');\n"
	const library = `{"name":"express","main":"index.js","files":["index.js","lib/"]}`
	tests := []struct {
		name    string
		files   map[string]string
		flagged bool
	}{
		{
			// expressjs/express at 43fca52: preflight answered green with
			// `node index.js` although nothing ever listens.
			name:    "library index re-exports its module",
			files:   map[string]string{"package.json": library, "index.js": expressIndex, "lib/express.js": "exports = module.exports = createApplication;\n"},
			flagged: true,
		},
		{
			name:    "esm default export without a server",
			files:   map[string]string{"package.json": `{"name":"lib","type":"module"}`, "index.js": "export default function slugify(s) { return s }\n"},
			flagged: true,
		},
		{
			name:  "entry exports the app and listens",
			files: map[string]string{"package.json": `{"name":"api"}`, "index.js": "const app = require('express')();\napp.listen(process.env.PORT);\nmodule.exports = app;\n"},
		},
		{
			name:  "entry re-exports a module that listens",
			files: map[string]string{"package.json": `{"name":"api"}`, "index.js": "module.exports = require('./server');\n", "server.js": "const app = require('express')();\napp.listen(process.env.PORT);\nmodule.exports = app;\n"},
		},
		{
			name:  "esm entry re-exports a module that serves",
			files: map[string]string{"package.json": `{"name":"api","type":"module"}`, "index.js": "export { default } from './src/app.mjs';\n", "src/app.mjs": "export default Bun.serve({ fetch() { return new Response('ok') } });\n"},
		},
		{
			name:  "entry only requires the server file",
			files: map[string]string{"package.json": `{"name":"api"}`, "index.js": "require('./src/server');\n"},
		},
		{
			name:  "main names a file that serves",
			files: map[string]string{"package.json": `{"name":"api","main":"src/main.js"}`, "src/main.js": "export default { port: 3000 };\nBun.serve({ fetch() { return new Response('ok') } });\n"},
		},
		{
			name:  "a start script decides what runs",
			files: map[string]string{"package.json": `{"name":"api","scripts":{"start":"node server/run.js"}}`, "index.js": expressIndex},
		},
		{
			name:  "a Procfile decides what runs",
			files: map[string]string{"package.json": library, "index.js": expressIndex, "Procfile": "web: node index.js\n"},
		},
		{
			name:  "gregale.yaml decides what runs",
			files: map[string]string{"package.json": library, "index.js": expressIndex, "gregale.yaml": "hosting:\n  start: node index.js\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fstest.MapFS{}
			for name, body := range tt.files {
				fsys[name] = &fstest.MapFile{Data: []byte(body)}
			}
			verdict, err := Assess(fsys)
			if err != nil {
				t.Fatalf("Assess: %v", err)
			}
			finding, found := findingByCode(verdict.Findings, "node_entry_exports_only")
			if found != tt.flagged {
				t.Fatalf("node_entry_exports_only found = %v, want %v (verdict %+v)", found, tt.flagged, verdict)
			}
			if !tt.flagged {
				return
			}
			if verdict.Level == LevelGreen {
				t.Errorf("Level = green; a library must not get a green light")
			}
			if finding.Level != LevelAmber || len(finding.Sources) == 0 {
				t.Errorf("finding = %+v, want amber with sources", finding)
			}
		})
	}
}

func findingByCode(findings []Finding, code string) (Finding, bool) {
	for _, f := range findings {
		if f.Code == code {
			return f, true
		}
	}
	return Finding{}, false
}
