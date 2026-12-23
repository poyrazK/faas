package journeys

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The month-close phase of TestProductControl. Only a closed UTC month can
// be finalized and a journey cannot close one, so it closes the month before
// the customer existed: a real statement, issued once, with nothing charged.
// A credit note needs a charge on a finalized statement, which no journey
// customer has; the phase proves the refusal instead, and the store contract
// tests (productDocumentWebhooksContract) cover an issued credit note.

// closedPeriod is the UTC month before now, as statements name periods.
func closedPeriod(now time.Time) string {
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0).Format("2006-01")
}

// journeyUUID is a random version 4 UUID for an idempotent request.
func journeyUUID(t *testing.T) string {
	t.Helper()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// billingArgs are a statements command's arguments for the closed month.
func (r *productControlRun) billingArgs(verb string, extra ...string) []string {
	args := []string{"product", "statements", verb, "--app", r.ops.slug, "--tenant", r.tenantID, "--period", r.closedMonth}
	return append(args, extra...)
}

// finalizeClosedMonth reviews and finalizes the closed month, then retries:
// the retry returns the same statement.
func (r *productControlRun) finalizeClosedMonth(t *testing.T) {
	if r.closedMonth == "" {
		t.Skip("no customer was assigned")
	}
	tg := r.ops.tg
	review := object(t, tg.ok(t, time.Minute, r.billingArgs("review", "--json")...).stdout)
	hash := str(review, "review_hash")
	if closed, _ := field(review, "closed").(bool); !closed || hash == "" || int64(num(review, "amount_millicents")) != 0 || int64(num(review, "starts")) != 0 {
		t.Fatalf("review of %s = %s; want a closed month with nothing charged", r.closedMonth, compact(review))
	}
	doc := object(t, tg.ok(t, time.Minute, r.billingArgs("finalize", "--review-hash", hash, "--json")...).stdout)
	if r.statementID = str(doc, "id"); r.statementID == "" || str(doc, "kind") != "statement" || str(doc, "period") != r.closedMonth ||
		str(doc, "tenant_id") != r.tenantID || int64(num(doc, "amount_millicents")) != 0 {
		t.Fatalf("finalize = %s; want a zero statement for %s", compact(doc), r.closedMonth)
	}
	again := object(t, tg.ok(t, time.Minute, r.billingArgs("finalize", "--review-hash", hash, "--json")...).stdout)
	if str(again, "id") != r.statementID {
		t.Fatalf("a retried finalize issued %s; want the same statement %s", str(again, "id"), r.statementID)
	}
}

// statementListed checks the owner and the customer both read the one
// statement of the closed month.
func (r *productControlRun) statementListed(t *testing.T) {
	if r.statementID == "" {
		t.Skip("no statement was finalized")
	}
	tg := r.ops.tg
	views := map[string][]byte{
		"owner": tg.ok(t, time.Minute, r.billingArgs("list", "--json")...).stdout,
		"customer": r.asCustomer(t, "product", "statements", "list", "--app", r.ops.slug, "--self",
			"--period", r.closedMonth, "--json").stdout,
	}
	for who, body := range views {
		var page struct {
			Documents []struct {
				ID   string `json:"id"`
				Kind string `json:"kind"`
			} `json:"documents"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatalf("%s statements list: %v: %s", who, err, tail(string(body), 500))
		}
		if len(page.Documents) != 1 || page.Documents[0].ID != r.statementID || page.Documents[0].Kind != "statement" {
			t.Fatalf("%s lists %s; want only statement %s", who, tail(string(body), 800), r.statementID)
		}
	}
}

// creditNeedsCharge checks a statement that charged no plan fee refuses a
// fee credit and issues no credit note.
func (r *productControlRun) creditNeedsCharge(t *testing.T) {
	if r.statementID == "" {
		t.Skip("no statement was finalized")
	}
	tg := r.ops.tg
	res := tg.run(t, time.Minute, r.billingArgs("credit", "--fee", "--id", journeyUUID(t), "--amount-millicents", "1",
		"--reason", "journey: nothing was charged")...)
	if res.exit == 0 || !strings.Contains(res.problem(), "product_billing_conflict") {
		t.Fatalf("a fee credit on a zero statement was not refused with product_billing_conflict (exit %d): %s", res.exit, tg.redact(res.problem()))
	}
	list := tg.ok(t, time.Minute, r.billingArgs("list", "--json")...).stdout
	if strings.Contains(string(list), "credit_note") {
		t.Fatalf("a refused credit left a credit note: %s", tail(string(list), 800))
	}
}

// statementWebhook waits for product.statement.issued: once, for the
// statement, although finalize ran twice.
func (r *productControlRun) statementWebhook(t *testing.T) {
	if r.statementID == "" || r.webhookID == "" {
		t.Skip("no statement was finalized or the owner webhook was not created")
	}
	eventually(t, "the owner webhook got the statement", 3*time.Minute, 5*time.Second, func() (bool, string) {
		events := productWebhookEvents(t, r.ops.tg, r.ops.slug, r.webhookID)
		issued := events["product.statement.issued"]
		if len(issued) > 1 || len(events["product.credit.issued"]) != 0 {
			t.Fatalf("statement and credit events = %v; want one statement, no credit", events)
		}
		if len(issued) == 0 {
			return false, compact(events)
		}
		d := issued[0]
		if str(d, "statement_id") != r.statementID || str(d, "tenant_id") != r.tenantID || str(d, "period") != r.closedMonth ||
			int64(num(d, "amount_millicents")) != 0 {
			t.Fatalf("product.statement.issued = %s; want statement %s for %s", compact(d), r.statementID, r.closedMonth)
		}
		return true, ""
	})
}
