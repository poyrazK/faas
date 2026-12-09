package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
)

var RequireSandboxCheckoutGrantForTest = requireSandboxCheckoutGrant

func (s *server) OpenSandboxCheckoutForTest(ctx context.Context, acct state.Account, req api.SandboxCheckoutRequest, maxBytes int64) (sandboxes.CheckoutArchive, *api.Problem) {
	return s.openSandboxCheckout(ctx, acct, req, maxBytes)
}
