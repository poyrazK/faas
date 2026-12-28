package apidserver

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/webhookdedupe"
	"github.com/onebox-faas/faas/pkg/wire"
)

// polarWebhook accepts Polar Standard Webhooks deliveries. The provider
// verifies the signature and translates Polar's subscription/order payloads
// into billing.Event before this handler touches account state.
func (s *server) polarWebhook(w http.ResponseWriter, r *http.Request) {
	rec := &webhookOutcomeWriter{ResponseWriter: w, status: http.StatusOK}
	w = rec
	defer rec.observe(s.ops, "polar_webhook", time.Now())
	if s.billingProvider == nil || providerName(s.billingProvider) != "polar" {
		s.log.Error("polar_webhook.no_provider", "provider", providerName(s.billingProvider), "err", "Polar is not the active billing provider")
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"polar webhook not configured", "Polar is not the active billing provider"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, api.WebhookMaxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad webhook", err.Error()))
		return
	}
	headers := map[string]string{
		"webhook-id":        r.Header.Get("webhook-id"),
		"webhook-timestamp": r.Header.Get("webhook-timestamp"),
		"webhook-signature": r.Header.Get("webhook-signature"),
	}
	ev, err := s.billingProvider.VerifyWebhook(body, headers, s.billingWebhookTolerance())
	if err != nil {
		s.log.Warn("polar_webhook.verify_failed", "err", logsanitize.Field(err.Error()))
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad signature", err.Error()))
		return
	}
	acct, err := s.lookupAccountByPolarID(r.Context(), ev.CustomerID)
	if err != nil {
		// A failed lookup stays retryable. A customer no account is bound to
		// (or a delivery without one) is acknowledged: redelivery cannot
		// change the answer, and Polar disables an endpoint after 10
		// consecutive failed deliveries, which would stop every account's
		// webhooks. Subscription reconciliation repairs an account whose
		// binding lands later (ADR-20261029094512).
		if ev.CustomerID != "" && !errors.Is(err, state.ErrNotFound) {
			s.log.Warn("polar_webhook.customer_lookup_failed", "customer_id", ev.CustomerID, "event_type", ev.Type.Name(), "err", err)
			api.WriteProblem(w, api.ErrCapacity("billing webhook customer binding unavailable"))
			return
		}
		level := slog.LevelInfo
		if ev.Type != billing.EventUnknown || ev.Invoice != nil {
			level = slog.LevelWarn
		}
		s.log.Log(r.Context(), level, "polar_webhook.unknown_customer", "customer_id", ev.CustomerID, "event_type", ev.Type.Name())
		// A paid AI credit pack goes to the account its order names, or is
		// recorded for an operator to refund.
		if ev.AICreditPackCents > 0 {
			if _, err := s.gregaleModels.ApplyBillingEvent(r.Context(), string(webhookdedupe.ProviderPolar), "", ev); err != nil {
				s.log.Error("polar webhook AI credit failed", "event_id", logsanitize.Field(ev.EventID), "err", err)
				api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
				return
			}
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	// Persist the invoice projection before claiming the delivery. A failed
	// database write must leave the delivery retryable; the natural-key upsert
	// makes this safe when Polar redelivers after the later business-state
	// processing succeeds.
	if err := s.persistBillingInvoice(r.Context(), string(webhookdedupe.ProviderPolar), acct, ev.PlanID, ev.Invoice); err != nil {
		s.log.Error("polar webhook invoice persistence failed", "event_id", logsanitize.Field(ev.EventID), "err", err)
		api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
		return
	}
	// An AI credit pack is a one-time purchase: it must not reach the
	// subscription and dunning steps below. The credit ledger keys on the
	// order or refund, so a redelivery changes nothing.
	if done, err := s.gregaleModels.ApplyBillingEvent(r.Context(), string(webhookdedupe.ProviderPolar), acct.ID, ev); err != nil {
		s.log.Error("polar webhook AI credit failed", "event_id", logsanitize.Field(ev.EventID), "err", err)
		api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
		return
	} else if done {
		if ev.Type == billing.EventPaymentSucceeded {
			s.startPolarInvoicePDF(r.Context(), ev)
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	// An order carrying a credit discount draws it from the credits once,
	// paid or not; like the projection, a failure stays retryable
	// (ADR-20261104212028).
	if err := s.drawCreditDiscount(r.Context(), acct, ev.Invoice); err != nil {
		s.log.Error("polar webhook credit discount draw failed", "event_id", logsanitize.Field(ev.EventID), "err", err)
		api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
		return
	}
	ev, stale := s.freshBillingEvent(r.Context(), ev)
	if stale {
		acctID := acct.ID
		s.audit.Emit(r.Context(), "billing.webhook_stale_ignored", &acctID, map[string]any{
			"provider":    webhookdedupe.ProviderPolar,
			"event_type":  ev.Type.Name(),
			"delivery_id": logsanitize.Field(ev.EventID),
		})
		w.WriteHeader(http.StatusOK)
		return
	}
	if s.handleSubscriptionEndedOutbox(w, r, "polar", ev, acct) {
		return
	}
	if s.handleAccountRestoredOutbox(w, r, "polar", ev, acct) {
		return
	}
	if s.handlePaymentFailedOutbox(w, r, "polar", ev, acct) {
		return
	}
	if ev.EventID != "" {
		now := time.Now().UTC()
		claimed, err := s.store.ClaimWebhookDelivery(
			r.Context(), webhookdedupe.ProviderPolar, ev.EventID,
			now.Add(-webhookdedupe.TTL), now.Add(webhookdedupe.TTL),
		)
		if err != nil {
			// Without an atomic durable claim, processing the event could
			// duplicate a subscription transition or refund audit row.
			// Return non-2xx so Polar retries instead of acknowledging an
			// event whose replay protection is unavailable.
			s.log.Error("polar webhook replay protection unavailable", "event_id", logsanitize.Field(ev.EventID), "err", err)
			api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
			return
		}
		if !claimed {
			acctID := acct.ID
			s.audit.Emit(r.Context(), "webhook.replay_rejected", &acctID, map[string]any{
				"provider":    webhookdedupe.ProviderPolar,
				"delivery_id": logsanitize.Field(ev.EventID),
			})
			w.WriteHeader(http.StatusOK)
			return
		}
	}
	if err := s.handlePolarBillingEvent(r.Context(), ev, acct); err != nil {
		s.log.Error("polar webhook state application failed", "event_id", logsanitize.Field(ev.EventID), "err", err)
		if releaser, ok := s.store.(state.WebhookDeliveryReleaser); ok {
			if releaseErr := releaser.ReleaseWebhookDelivery(r.Context(), string(webhookdedupe.ProviderPolar), ev.EventID); releaseErr != nil {
				s.log.Error("polar webhook replay claim rollback failed", "event_id", logsanitize.Field(ev.EventID), "err", releaseErr)
			}
		}
		api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
		return
	}
	// Invoice generation is an asynchronous enrichment and must not sit on
	// the webhook acknowledgement path. Polar recommends a fast response and
	// retries deliveries when the handler is slow. The durable invoice
	// projection and entitlement transition above are complete before this
	// best-effort retry worker starts; Polar's later order.updated delivery
	// fills in the PDF availability flag.
	s.startPolarInvoicePDF(r.Context(), ev)
	w.WriteHeader(http.StatusOK)
}

//nolint:contextcheck // The worker intentionally outlives the acknowledged webhook request; it preserves context values while applying its own 30-second timeout.
func (s *server) requestPolarInvoicePDFAsync(parentCtx context.Context, requester billing.InvoicePDFRequester, orderID, eventID string) {
	if requester == nil || orderID == "" {
		return
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	go func(parentCtx context.Context) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(parentCtx), 30*time.Second)
		defer cancel()
		var lastErr error
		for attempt := 1; attempt <= 3; attempt++ {
			if err := requester.RequestInvoicePDF(ctx, orderID); err == nil {
				return
			} else {
				lastErr = err
			}
			if attempt == 3 {
				break
			}
			timer := time.NewTimer(time.Duration(attempt) * 500 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		s.log.Error("polar webhook invoice PDF request failed after retries",
			"event_id", logsanitize.Field(eventID),
			"order_id", logsanitize.Field(orderID),
			"err", lastErr)
	}(parentCtx)
}

func (s *server) lookupAccountByPolarID(ctx context.Context, polarID string) (state.Account, error) {
	return s.lookupBillingAccount(ctx, "polar", polarID)
}

func (s *server) startPolarInvoicePDF(ctx context.Context, ev billing.Event) {
	if ev.Type == billing.EventPaymentSucceeded && ev.Invoice != nil && !ev.Invoice.PDFAvailable {
		if requester, ok := s.billingProvider.(billing.InvoicePDFRequester); ok {
			s.requestPolarInvoicePDFAsync(ctx, requester, ev.Invoice.ProviderInvoiceID, ev.EventID)
		}
	}
}

// webhookOutcomeWriter records the status a provider webhook handler answered
// with. Polar disables an endpoint after ten consecutive non-2xx deliveries,
// so each answer is counted as apid_ops_total{op,code} with code ok (2xx),
// rejected (4xx) or unavailable (5xx), and FaasPolarWebhookFailing fires
// before Polar gives up on the endpoint (ADR-20261029180000).
type webhookOutcomeWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *webhookOutcomeWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.status, w.wroteHeader = status, true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *webhookOutcomeWriter) Write(b []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(b)
}

func (w *webhookOutcomeWriter) observe(ops *wire.OpsMetrics, op string, start time.Time) {
	if ops == nil {
		return
	}
	code := "ok"
	switch {
	case w.status >= http.StatusInternalServerError:
		code = "unavailable"
	case w.status >= http.StatusBadRequest:
		code = "rejected"
	}
	ops.ObserveCode(op, code, time.Since(start))
}
