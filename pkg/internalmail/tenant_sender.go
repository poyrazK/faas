package internalmail

import (
	"context"

	"github.com/google/uuid"
)

// Keyless email bindings (ADR-20261209094951 §6): apid names the app whose
// workload token sent a tenant message, and lists only that app's messages
// for it.

// TenantSenderAppHeader carries the sending app's ID on a tenant send.
const TenantSenderAppHeader = "X-Gregale-Sender-App"

// TenantSenderAppQuery filters the tenant message log to one app's sends.
const TenantSenderAppQuery = "sender_app"

type senderAppKey struct{}

func withSenderApp(ctx context.Context, app string) context.Context {
	return context.WithValue(ctx, senderAppKey{}, app)
}

func senderAppFrom(ctx context.Context) string {
	app, _ := ctx.Value(senderAppKey{}).(string)
	return app
}

// canonicalSenderApp reports a lowercase hyphenated UUID.
func canonicalSenderApp(app string) bool {
	u, err := uuid.Parse(app)
	return err == nil && u.String() == app
}
