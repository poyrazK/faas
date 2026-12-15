package promotionstatus

import "github.com/onebox-faas/faas/pkg/api"

func summarizeWriter(receipt *api.ProjectPromotionPostgresWriterReceipt, queue queueState) *GateSummary {
	if receipt == nil {
		return nil
	}
	observed := receipt.Admission
	if observed.CheckedAt.IsZero() || !observed.Verdict.Matches(observed.Verdict.Evidence) {
		return nil
	}
	phase := "admission"
	if dispatch := receipt.Dispatch; dispatch != nil {
		gate := dispatch.Verdict
		if dispatch.CheckedAt.IsZero() || gate.Evidence != observed.Verdict.Evidence || gate.Status == "" || gate.Code == "" ||
			(gate.Status == "passed" && !gate.SamePassingRun(observed.Verdict)) {
			return nil
		}
		phase, observed = "dispatch", *dispatch
	}
	gate := observed.Verdict
	summary := &GateSummary{
		Phase: phase, Status: gate.Status, Code: gate.Code, CheckedAt: observed.CheckedAt,
		WaitDeadline: queue.deadline, NextAction: NoAction,
		ObservedDispatchBlocker: phase == "dispatch" && gate.Status != "passed",
		requiresReview:          gate.Status != "passed" && !gate.Retryable(),
	}
	switch {
	case summary.requiresReview:
		summary.NextAction = ReviewNewPlan
		reason := "The writer verdict requires review."
		switch gate.Code {
		case "postgres_writer_promotion_snapshot_changed":
			reason = "The reviewed promotion snapshot or writer rehearsal changed."
		case "postgres_writer_source_release_changed":
			reason = "The source release changed since writer admission."
		case "postgres_writer_destination_release_changed":
			reason = "The destination release changed since writer admission."
		}
		summary.NextStep = reason + " Check writer evidence for the current releases and review a new promotion plan."
	case queue.timedOut:
		summary.NextAction = ReviewNewPlan
		summary.NextStep = "The queue wait deadline elapsed. Confirm the promotion's final status and review current releases and writer evidence before starting a new promotion."
	case queue.intentChanged:
		summary.NextAction = ReviewNewPlan
		summary.NextStep = "The queued promotion inputs changed. Check writer evidence for the current releases and review a new promotion plan."
	case queue.waiting:
		summary.NextAction = PollPromotion
		summary.NextStep = "The promotion is queued. Poll the same promotion for its dispatch status."
		if gate.Retryable() {
			summary.NextStep = "The writer recheck is pending or temporarily unavailable. Poll the same promotion while its queue deadline is open."
		}
	case phase == "admission":
		summary.NextStep = "Writer evidence passed at admission. Check the promotion status for its outcome."
	case gate.Status == "passed":
		summary.NextStep = "Writer evidence passed the dispatch recheck. Check the promotion status for its outcome."
	default:
		summary.NextStep = "Check the promotion status for its outcome and current writer evidence before planning another promotion."
	}
	return summary
}
