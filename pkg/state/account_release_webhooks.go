package state

import "github.com/onebox-faas/faas/pkg/api"

// validAccountReleaseWebhookFilter is the in-memory counterpart of the
// app_webhooks_scope_chk constraint. Account receivers must opt in to a
// non-empty subset of release and environment events, never a wildcard.
func validAccountReleaseWebhookFilter(events []string) bool {
	if len(events) == 0 || len(events) > api.AccountWebhookEventFilterMax {
		return false
	}
	seen := make(map[string]struct{}, len(events))
	for _, event := range events {
		switch AppWebhookEvent(event) {
		case AppWebhookEvent(api.ExecutionPipelineFinishedWebhookEvent), AppWebhookEvent(api.RunBudgetThresholdWebhookEvent), AppWebhookEventExecutionFinished, AppWebhookEventDeploymentLive, AppWebhookEventDeploymentFailed,
			AppWebhookEventRolloutCompleted, AppWebhookEventRolloutAborted, AppWebhookEventReleaseNotesReady, AppWebhookEventEnvironmentGitOpsChanged,
			AppWebhookEvent(api.AgentRunFinishedWebhookEvent), AppWebhookEvent(api.AgentRunApprovalRequestedWebhookEvent),
			AppWebhookEvent(api.AgentRunToolCallRequestedWebhookEvent),
			AppWebhookEvent(api.AgentConversationRepliedWebhookEvent), AppWebhookEvent(api.AgentConversationMessageFailedWebhookEvent),
			AppWebhookEvent(api.AgentSchedulePausedWebhookEvent), AppWebhookEvent(api.AgentCustomerLimitWebhookEvent),
			AppWebhookEvent(api.AgentPurchasePaidWebhookEvent), AppWebhookEvent(api.AgentPurchaseRefusedWebhookEvent),
			AppWebhookEvent(api.AgentPurchaseUnknownWebhookEvent), AppWebhookEvent(api.AgentPurchaseNotPaidWebhookEvent),
			AppWebhookEvent(api.TenantConnectionConnectedWebhookEvent), AppWebhookEvent(api.TenantConnectionReconnectRequiredWebhookEvent),
			AppWebhookEvent(api.AgentApprovalRequestedWebhookEvent), AppWebhookEvent(api.AgentApprovalApprovedWebhookEvent),
			AppWebhookEvent(api.AgentApprovalDeniedWebhookEvent), AppWebhookEvent(api.AgentConnectionPausedWebhookEvent),
			AppWebhookEvent(api.SandboxEventReady), AppWebhookEvent(api.SandboxEventPaused),
			AppWebhookEvent(api.SandboxEventResumed), AppWebhookEvent(api.SandboxEventEnded), AppWebhookEvent(api.SandboxEventExpiring),
			AppWebhookEvent(api.SandboxEventJobFinished), AppWebhookEvent(api.SandboxEventActionFinished),
			AppWebhookEvent(api.SandboxEventRecordingFinished), AppWebhookEvent(api.SandboxEventRunFinished),
			AppWebhookEvent(api.SandboxEventPipelineFinished),
			AppWebhookEvent(api.SandboxEventPipelineSuperseded), AppWebhookEvent(api.SandboxEventStageRetryScheduled),
			AppWebhookEvent(api.SandboxEventPipelineBudgetExceeded):
		default:
			return false
		}
		if _, duplicate := seen[event]; duplicate {
			return false
		}
		seen[event] = struct{}{}
	}
	return true
}
