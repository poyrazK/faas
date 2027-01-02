from typing import Literal

CreateAccountReleaseWebhookRequestEventFilterItem = Literal[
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

CREATE_ACCOUNT_RELEASE_WEBHOOK_REQUEST_EVENT_FILTER_ITEM_VALUES: set[
    CreateAccountReleaseWebhookRequestEventFilterItem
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


def check_create_account_release_webhook_request_event_filter_item(
    value: str,
) -> CreateAccountReleaseWebhookRequestEventFilterItem:
    if value in CREATE_ACCOUNT_RELEASE_WEBHOOK_REQUEST_EVENT_FILTER_ITEM_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {CREATE_ACCOUNT_RELEASE_WEBHOOK_REQUEST_EVENT_FILTER_ITEM_VALUES!r}"
    )
