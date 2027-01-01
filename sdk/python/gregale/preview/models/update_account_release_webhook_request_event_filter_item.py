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
    "release.notes.ready",
    "rollout.aborted",
    "rollout.completed",
    "sandbox.action.finished",
    "sandbox.connections_refused",
    "sandbox.ended",
    "sandbox.expiring",
    "sandbox.job.finished",
    "sandbox.paused",
    "sandbox.pipeline.budget_exceeded",
    "sandbox.pipeline.finished",
    "sandbox.pipeline.superseded",
    "sandbox.ready",
    "sandbox.recording.finished",
    "sandbox.resumed",
    "sandbox.run.finished",
    "sandbox.stage.retry_scheduled",
    "sandbox.upload_limit_reached",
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
    "release.notes.ready",
    "rollout.aborted",
    "rollout.completed",
    "sandbox.action.finished",
    "sandbox.connections_refused",
    "sandbox.ended",
    "sandbox.expiring",
    "sandbox.job.finished",
    "sandbox.paused",
    "sandbox.pipeline.budget_exceeded",
    "sandbox.pipeline.finished",
    "sandbox.pipeline.superseded",
    "sandbox.ready",
    "sandbox.recording.finished",
    "sandbox.resumed",
    "sandbox.run.finished",
    "sandbox.stage.retry_scheduled",
    "sandbox.upload_limit_reached",
}


def check_update_account_release_webhook_request_event_filter_item(
    value: str,
) -> UpdateAccountReleaseWebhookRequestEventFilterItem:
    if value in UPDATE_ACCOUNT_RELEASE_WEBHOOK_REQUEST_EVENT_FILTER_ITEM_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {UPDATE_ACCOUNT_RELEASE_WEBHOOK_REQUEST_EVENT_FILTER_ITEM_VALUES!r}"
    )
