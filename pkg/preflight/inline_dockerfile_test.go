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
