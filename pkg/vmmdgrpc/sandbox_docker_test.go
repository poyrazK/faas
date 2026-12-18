// adr: 20261207161113 §1, §3 — docker reaches fcvm from the start frame,
// never on the desktop base, and a Docker refusal reaches schedd and agentd
// as a stable code with the guest's reason.
package vmmdgrpc

import (
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

func dockerStartFrame(base string) *vmmdpb.RunSandboxStart {
	return &vmmdpb.RunSandboxStart{Instance: "i-1", SandboxId: "sbx-1", AccountId: "acct", Plan: string(api.PlanPro),
		BaseKey: base, LayerKey: "base/sandbox-layer-v1-amd64.ext4", VcpuCount: 1, MemSizeMib: 1024, CpuMillicores: 1000,
		NetworkMode: api.SandboxNetworkRegistries, Docker: true}
}

func TestSandboxStartCarriesDocker(t *testing.T) {
	wake, problem := sandboxStartFromProto(dockerStartFrame("base/runner-agent-amd64.ext4"))
	if problem != nil || !wake.Docker {
		t.Fatalf("docker start = %+v, %v", wake.Docker, problem)
	}
	frame := dockerStartFrame("base/runner-agent-amd64.ext4")
	frame.Docker = false
	if wake, problem := sandboxStartFromProto(frame); problem != nil || wake.Docker {
		t.Fatalf("plain start = %+v, %v", wake.Docker, problem)
	}
	desktop := dockerStartFrame(storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64"))
	if _, problem := sandboxStartFromProto(desktop); problem == nil || problem.Code != api.CodeValidation {
		t.Fatalf("docker on the desktop base = %v, want a validation problem", problem)
	}
}

func TestSandboxDockerUnavailableProblem(t *testing.T) {
	err := fmt.Errorf("wake sandbox: %w", &fcvm.SandboxDockerError{Instance: "i-1", Detail: "this image has no Docker Engine"})
	wireErr := grpcerr.ToStatus(toProblem(err))
	roundTrip, ok := grpcerr.FromStatus(wireErr)
	if status.Code(wireErr) != codes.FailedPrecondition || !ok || roundTrip.Code != api.CodeSandboxDockerUnavailable ||
		roundTrip.Detail != "this image has no Docker Engine" {
		t.Fatalf("docker refusal = %v (%+v)", wireErr, roundTrip)
	}
}
