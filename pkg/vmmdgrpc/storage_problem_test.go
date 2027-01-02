package vmmdgrpc

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/smithy-go"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/whycopy"
)

// schedd stores what a boot answered on the deployment, so an object store's
// own error, with its keys, hosts and request IDs, stays in vmmd's log.
func TestStorageSafeProblemKeepsStorageInternalsOut(t *testing.T) {
	refused := &smithy.OperationError{ServiceID: "S3", OperationName: "GetObject", Err: errors.New("HostID: tx-internal")}
	err := errors.Join(fcvm.ErrWakeNotStarted, fmt.Errorf("vmm: storage get %q: %w", "layers/a", refused))
	if p := storageSafeProblem(err); p.Code != "internal" || p.Detail != whycopy.ArtifactStorageFailedDetail {
		t.Fatalf("problem = %+v", p)
	}
	if got := wakeStatus(err).Error(); strings.Contains(got, "tx-internal") || strings.Contains(got, "layers/a") {
		t.Fatalf("status shows the store's text: %s", got)
	}
	if p := storageSafeProblem(errors.New("jailer exited")); !strings.Contains(p.Detail, "jailer exited") {
		t.Fatalf("another failure lost its text: %+v", p)
	}
}

// schedd parks an idle app for CodeCapacity, which frees no volume disk, so an
// app's volumes answer another code than a session's.
func TestVolumeDiskRefusals(t *testing.T) {
	for err, code := range map[error]string{
		fcvm.ErrSandboxVolumeDiskFull: api.CodeCapacity,
		fcvm.ErrVolumeReadCacheFull:   api.CodeInternal,
	} {
		if p := toProblem(fmt.Errorf("wake: %w", err)); p.Code != code || p.Title != api.NodeVolumeDiskFullTitle {
			t.Errorf("%v: %s %q", err, p.Code, p.Title)
		}
	}
}
