// adr: 20261207190000
package preflight

import (
	"strings"
	"testing"
)

// A Compose inline Dockerfile builds with Docker, and its contents get the
// Dockerfile contract rules, though no file in the source holds it.
func TestAssess_InlineDockerfileService(t *testing.T) {
	fsys := mapFS(map[string]string{
		"compose.yml": `services:
  api:
    build:
      context: api
      dockerfile_inline: |
        FROM node:22
        VOLUME /data
        CMD ["node", "server.js"]
  web:
    build:
      context: web
`,
		"api/package.json": `{"name":"api"}`,
		"web/Dockerfile":   "FROM node:22\n",
	})
	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	api := serviceNamed(t, verdict.Services, "api")
	if api.Profile.Framework != "docker" {
		t.Errorf("api profile = %+v, want docker", api.Profile)
	}
	f, ok := codeIn(api.Findings, "durable_local_disk")
	if !ok || !strings.Contains(f.Sources[0], "build.dockerfile_inline") {
		t.Errorf("api findings = %+v, want durable_local_disk from the inline Dockerfile", api.Findings)
	}
	if web := serviceNamed(t, verdict.Services, "web"); web.Profile.DockerfilePath != "web/Dockerfile" {
		t.Errorf("web profile = %+v", web.Profile)
	}
}

// The context's own Dockerfile is not the build's when the service declares an
// inline one: it is neither reported nor scanned.
func TestAssess_InlineDockerfileIgnoresTheContextDockerfile(t *testing.T) {
	fsys := mapFS(map[string]string{
		"compose.yml": `services:
  api:
    build:
      context: api
      dockerfile_inline: FROM node:22
  web:
    build:
      context: web
`,
		"api/Dockerfile": "FROM node:22\nVOLUME /data\n",
		"web/Dockerfile": "FROM node:22\n",
	})
	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	api := serviceNamed(t, verdict.Services, "api")
	if api.Profile.DockerfilePath != "" {
		t.Errorf("api profile = %+v, want no source Dockerfile", api.Profile)
	}
	if _, ok := codeIn(api.Findings, "durable_local_disk"); ok {
		t.Errorf("api findings = %+v, flagged the Dockerfile the build ignores", api.Findings)
	}
}

// A single service building the root from an inline Dockerfile gets its own
// verdict: the root verdict would describe a Railpack build instead.
func TestAssess_InlineDockerfileAtTheRoot(t *testing.T) {
	fsys := mapFS(map[string]string{
		"compose.yml":  "services:\n  web:\n    build:\n      dockerfile_inline: |\n        FROM node:22\n        VOLUME /data\n",
		"package.json": `{"name":"web"}`,
	})
	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	web := serviceNamed(t, verdict.Services, "web")
	if _, ok := codeIn(web.Findings, "durable_local_disk"); !ok || web.Profile.Framework != "docker" {
		t.Errorf("web = %+v, want a docker verdict flagging the inline VOLUME", web)
	}
}
