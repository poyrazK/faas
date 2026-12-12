package internalmail

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
)

// Inbound bounces (ADR-20261209094951 slice 3c). Remote servers send late
// bounces to bounce+<recipient UUID>@bounces.<domain>; the relay's inbound
// MX pipes each one here through mail-report --inbound. These reports are
// unauthenticated, so one is recorded only when it is a delivery status
// report whose returned headers name the Message-ID and recipient ID Gregale
// sent to that very recipient, address and sending domain (the provider
// feedback correlation). Anything else is answered "discarded" so the relay
// drops it instead of retrying.

// InboundReportPath receives inbound bounces from the relay's bounce MX.
const InboundReportPath = APIPath + "/reports/inbound"

// inboundSourceID is the suppression evidence source of inbound bounces.
const inboundSourceID = "inbound_mx"

// inboundCodePrefix marks the code of an inbound bounce. Its only proof is
// the recipient's own copy of the message, so a recipient can forge one: it
// suppresses that recipient's address, but never counts toward the sender's
// bounce rate (the tenant abuse window) or domain reputation, which match
// only codes starting "dsn_5.".
const inboundCodePrefix = "inbound_"

// parseInboundBounce correlates one inbound message with the recipient its
// envelope names. ok is false for anything that is not such a bounce.
func parseInboundBounce(sender, recipient string, raw []byte) (Report, bool) {
	id, err := bounceRecipientID(recipient)
	if err != nil || sender != "<>" {
		return Report{}, false
	}
	parsed, err := parseFeedback(raw)
	if err != nil || parsed.format != "dsn" || parsed.report.RecipientID != id {
		return Report{}, false
	}
	// Re-delivery of the same bounce keeps its Message-ID and envelope.
	digest := sha256.Sum256([]byte(parsed.identity + "\x00" + id))
	parsed.report.EventID = "inbound-dsn:" + hex.EncodeToString(digest[:])
	parsed.report.Code = inboundCodePrefix + parsed.report.Code
	parsed.report.suppressionSource = suppressionSource{kind: "provider", id: inboundSourceID}
	return parsed.report, true
}

func (s *Service) postInboundReport(w http.ResponseWriter, r *http.Request) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "message/rfc822" {
		writeProblem(w, http.StatusUnsupportedMediaType, "message_required")
		return
	}
	if len(r.Header.Values(ReportSenderHeader)) != 1 || len(r.Header.Values(ReportRecipientHeader)) != 1 {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, api.InternalMailMaxFeedbackBytes))
	if err != nil {
		decodeProblem(w, err)
		return
	}
	discarded := map[string]string{"status": "discarded"}
	report, ok := parseInboundBounce(r.Header.Get(ReportSenderHeader), r.Header.Get(ReportRecipientHeader), raw)
	if !ok {
		respond(w, discarded, nil, http.StatusOK)
		return
	}
	err = s.recordReport(r.Context(), report)
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrInvalid) || errors.Is(err, ErrConflict) {
		// An unknown recipient, a mismatched address or domain, or a
		// contradictory repeat is not evidence; retrying cannot change that.
		respond(w, discarded, nil, http.StatusOK)
		return
	}
	respond(w, map[string]string{"status": "recorded"}, err, http.StatusOK)
}
