package apidserver_test

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// An apid without FAAS_HOST_AGE_IDENTITY_PATH has no host identities. The
// realtime reconciler asks for them in the background, so a panic there ends
// the whole daemon.
func TestHostIdentitiesWithoutAHostKey(t *testing.T) {
	previous := *apidserver.MfaIdentities
	*apidserver.MfaIdentities = nil
	t.Cleanup(func() { *apidserver.MfaIdentities = previous })
	if got := (*apidserver.HostIdentitiesForUnseal)(context.Background()); len(got) != 0 {
		t.Fatalf("identities without a host key: %d", len(got))
	}
}
