from typing import Literal

UpdateAccountReleaseWebhookRequestEventFilterItem = Literal[
    "agent.approval.approved",
    "agent.approval.denied",
    "agent.approval.requested",
    "agent.connection.paused",
    "deployment.failed",
    "deployment.live",
    "environment.gitops.changed",
    "execution.budget.threshold",
    "execution.finished",
    "execution.pipeline.finished",
    "rollout.aborted",
    "rollout.completed",
    "sandbox.action.finished",
    "sandbox.ended",
    "sandbox.job.finished",
    "sandbox.paused",
    "sandbox.ready",
    "sandbox.recording.finished",
    "sandbox.resumed",
]

UPDATE_ACCOUNT_RELEASE_WEBHOOK_REQUEST_EVENT_FILTER_ITEM_VALUES: set[
    UpdateAccountReleaseWebhookRequestEventFilterItem
] = {
    "agent.approval.approved",
    "agent.approval.denied",
    "agent.approval.requested",
    "agent.connection.paused",
    "deployment.failed",
    "deployment.live",
    "environment.gitops.changed",
    "execution.budget.threshold",
    "execution.finished",
    "execution.pipeline.finished",
    "rollout.aborted",
    "rollout.completed",
    "sandbox.action.finished",
    "sandbox.ended",
    "sandbox.job.finished",
    "sandbox.paused",
    "sandbox.ready",
    "sandbox.recording.finished",
    "sandbox.resumed",
}


def check_update_account_release_webhook_request_event_filter_item(
    value: str,
) -> UpdateAccountReleaseWebhookRequestEventFilterItem:
    if value in UPDATE_ACCOUNT_RELEASE_WEBHOOK_REQUEST_EVENT_FILTER_ITEM_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {UPDATE_ACCOUNT_RELEASE_WEBHOOK_REQUEST_EVENT_FILTER_ITEM_VALUES!r}"
    )
