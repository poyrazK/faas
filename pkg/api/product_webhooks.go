package api

import "slices"

// ProductWebhookEvents are the Product Control events a product app's
// webhook may name (ADR-20261217075549). Only a webhook that names one
// receives it; a webhook with no filter does not. They are offered only to
// an account the product_control flag releases, and stay out of the public
// OpenAPI vocabulary (AllowedAppWebhookEvents) while Product Control is
// internal.
var ProductWebhookEvents = []string{
	ProductEventCustomerCreated, ProductEventCustomerPlanChanged,
	ProductEventCustomerTrialConverted, ProductEventCustomerTrialFellBack,
	ProductEventCustomerPaymentMethodSaved, ProductEventCustomerPaymentMethodRemoved,
	ProductEventCustomerSuspended, ProductEventCustomerUnsuspended,
	ProductEventCustomerOverdueBlocked, ProductEventCustomerOverdueUnblocked,
	ProductEventRunFinished,
	ProductEventKeyCreated, ProductEventKeyRotated, ProductEventKeyRevoked,
	ProductEventStatementIssued, ProductEventCreditIssued, ProductEventCapReached,
}

// ProductWebhookEvent reports whether event is one of ProductWebhookEvents.
func ProductWebhookEvent(event string) bool { return slices.Contains(ProductWebhookEvents, event) }

// ProductCapKinds are the admission caps whose first refusal in a month
// publishes product.cap_reached.
var ProductCapKinds = []string{"product_monthly_starts", "product_usage_limit", "product_key_monthly_starts", "product_key_monthly_units"}
