package promotionstatus

import (
	"encoding/hex"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

func summarizeSchema(receipt *api.ProjectPromotionPostgresSchemaReceipt, queue queueState) *GateSummary {
	if receipt == nil {
		return nil
	}
	observed := receipt.Admission
	fingerprint := observed.Verdict.ManifestSHA256
	if observed.CheckedAt.IsZero() || observed.Verdict.Status != "match" || observed.Verdict.Code == "" ||
		len(fingerprint) != 64 || strings.ToLower(fingerprint) != fingerprint {
		return nil
	}
	if _, err := hex.DecodeString(fingerprint); err != nil {
		return nil
	}
	phase := "admission"
	if dispatch := receipt.Dispatch; dispatch != nil {
		gate := dispatch.Verdict
		if dispatch.CheckedAt.IsZero() || gate.ManifestSHA256 != fingerprint || gate.Code == "" ||
			(gate.Status != "match" && gate.Status != "drift" && gate.Status != "unknown") {
			return nil
		}
		phase, observed = "dispatch", *dispatch
	}
	gate := observed.Verdict
	summary := &GateSummary{
		Phase: phase, Status: gate.Status, Code: gate.Code, CheckedAt: observed.CheckedAt,
		ManifestSHA256: fingerprint, WaitDeadline: queue.deadline, NextAction: NoAction,
		ObservedDispatchBlocker: phase == "dispatch" && gate.Status != "match",
		requiresReview:          gate.RequiresReview(),
	}
	switch {
	case summary.requiresReview:
		summary.NextAction = ReviewNewPlan
		switch gate.Code {
		case "postgres_schema_inventory_mismatch":
			summary.NextStep = "The destination PostgreSQL database inventory changed. Review the bindings and their approved baselines before planning a new promotion."
		case "postgres_schema_destination_mismatch":
			summary.NextStep = "The destination environment changed. Review the replacement destination and its own schema baseline before planning a new promotion."
		default:
			summary.NextStep = "The destination PostgreSQL schema drifted. Compare the destination with the approved schema baseline and review a new promotion plan."
		}
	case queue.timedOut:
		summary.NextAction = ReviewNewPlan
		summary.NextStep = "The queue wait deadline elapsed. Confirm the promotion's final status and review the destination against the approved schema baseline before starting a new promotion."
	case queue.waiting:
		summary.NextAction = PollPromotion
		summary.NextStep = "The promotion is queued. Poll the same promotion for its dispatch status."
		if summary.ObservedDispatchBlocker {
			summary.NextStep = "The destination PostgreSQL schema recheck is temporarily unavailable. Poll the same promotion while its queue deadline is open."
		}
	case summary.ObservedDispatchBlocker:
		summary.NextStep = "The last PostgreSQL schema recheck was unavailable. Check the promotion status for its outcome."
	case phase == "admission":
		summary.NextStep = "The destination PostgreSQL schema matched at admission. Check the promotion status for its outcome."
	default:
		summary.NextStep = "The destination PostgreSQL schema matched at dispatch. Check the promotion status for its outcome."
	}
	return summary
}
