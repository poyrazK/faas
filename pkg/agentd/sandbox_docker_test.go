// adr: 20261207161113 §1 — a boot vmmd refused because Docker did not start
// ends the session as docker_unavailable with the guest's reason, not as a
// plan rejection or a requeue.
package agentd

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
)

func TestDockerRefused(t *testing.T) {
	wire := grpcerr.ToStatus(api.NewProblem(409, api.CodeSandboxDockerUnavailable, "Docker unavailable", "this image has no Docker Engine"))
	p := dockerRefused(wire)
	if p == nil || p.Detail != "this image has no Docker Engine" {
		t.Fatalf("dockerRefused = %+v", p)
	}
	for _, err := range []error{
		grpcerr.ToStatus(api.NewProblem(409, api.CodeSandboxEgressProxyUnavailable, "Egress proxy unavailable", "x")),
		errors.New("stream ended"),
		nil,
	} {
		if p := dockerRefused(err); p != nil {
			t.Errorf("dockerRefused(%v) = %+v, want nil", err, p)
		}
	}
}
