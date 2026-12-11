package vmmdgrpc

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/forwardstream"
)

// awaitBridgeCompletion: see forwardstream.AwaitBridgeCompletion.
func awaitBridgeCompletion(ctx context.Context, client *http.Client, exchange string) error {
	return forwardstream.AwaitBridgeCompletion(ctx, client, exchange)
}
