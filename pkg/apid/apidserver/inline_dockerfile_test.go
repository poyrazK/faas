// adr: 20261207190000
package apidserver_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// A Compose inline Dockerfile gets the accept-time stateless checks a source
// Dockerfile gets, though no scan of the source reads it.
func TestInlineDockerfileProblem(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options *api.DockerfileBuildOptions
		want    string
	}{
		{"no options", nil, ""},
		{"no inline Dockerfile", &api.DockerfileBuildOptions{Target: "web"}, ""},
		{"clean", &api.DockerfileBuildOptions{Inline: "FROM node:22\nCMD [\"node\", \"server.js\"]\n"}, ""},
		{"datastore", &api.DockerfileBuildOptions{Inline: "FROM postgres:17\n"}, "datastore"},
		{"volume", &api.DockerfileBuildOptions{Inline: "FROM node:22\nVOLUME /data\n"}, "VOLUME /data"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prob := apidserver.InlineDockerfileProblem(tc.options)
			if tc.want == "" {
				if prob != nil {
					t.Fatalf("problem = %+v, want none", prob)
				}
				return
			}
			if prob == nil || prob.Code != api.CodeStatelessOnlyViolation || !strings.Contains(prob.Detail, tc.want) {
				t.Fatalf("problem = %+v, want a stateless refusal naming %q", prob, tc.want)
			}
		})
	}
}
