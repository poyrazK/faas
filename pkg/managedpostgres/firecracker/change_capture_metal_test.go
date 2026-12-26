//go:build metal && linux

// adr: 1027, 20261112140000
package firecracker

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// Workers on table changes on a database VM: every session, the relay's
// included, goes through pgproxy, and the relay's login is made by schedd.
func TestMetalChangeCapture(t *testing.T) {
	workdir, base := os.Getenv("FAAS_DBVM_WORKDIR"), os.Getenv("FAAS_DBVM_BASE")
	if workdir == "" || base == "" {
		t.Skip("set FAAS_DBVM_WORKDIR and FAAS_DBVM_BASE to run the driver metal test")
	}
	st := newMetalStack(t, workdir, base)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	id := uuid.NewString()
	t.Cleanup(func() { _ = st.sched.Delete(context.Background(), id) })
	provisionReady(ctx, t, st.p, managedpostgres.ProvisionRequest{ResourceID: id, Spec: devSpec()})
	if err := st.sched.Park(ctx, id); err != nil {
		t.Fatal(err)
	}
	exerciseChangeCapture(ctx, t, st.p, id, connectThroughProxy(st.proxyAddr))
}
