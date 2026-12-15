package product

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productemail"
)

// adr: 20261022180921 — amendment 1: each trial phase has its own email text,
// which names no price and no card data.
func TestEmailMessageTrialKinds(t *testing.T) {
	s := &Service{EmailOrigin: "https://api.example.test"}
	sub := productemail.Subscription{AppSlug: "exports"}
	tenant := "7d8a3c1e-55aa-4c11-9c0b-2f0d4b1e6a10"
	for kind, want := range map[string]string{
		api.ProductTrialEndsSoon:     "ends in 3 days",
		api.ProductTrialEndsTomorrow: "ends tomorrow",
		api.ProductTrialConverted:    "plan continues",
		api.ProductTrialFellBack:     "moved to a free plan",
	} {
		t.Run(kind, func(t *testing.T) {
			d := productemail.Delivery{ProductEmailDelivery: api.ProductEmailDelivery{ID: "delivery", Kind: kind}, Notification: api.ProductNotification{ID: "trial/" + tenant, ReferenceID: tenant, Kind: kind}}
			msg, err := s.emailMessage(sub, d, "payer@example.test", "https://api.example.test/v1/product-control/email/unsubscribe?token=t")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(msg.TextBody, want) || !strings.Contains(msg.HTMLBody, want) || !strings.Contains(msg.TextBody, "/v1/product-control/portal?app=exports") {
				t.Fatalf("message for %s = %q", kind, msg.TextBody)
			}
		})
	}
}
