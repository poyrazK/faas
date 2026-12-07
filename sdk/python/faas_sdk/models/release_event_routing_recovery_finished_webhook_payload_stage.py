from typing import Literal

ReleaseEventRoutingRecoveryFinishedWebhookPayloadStage = Literal["handler", "routing"]

RELEASE_EVENT_ROUTING_RECOVERY_FINISHED_WEBHOOK_PAYLOAD_STAGE_VALUES: set[
    ReleaseEventRoutingRecoveryFinishedWebhookPayloadStage
] = {
    "handler",
    "routing",
}


def check_release_event_routing_recovery_finished_webhook_payload_stage(
    value: str,
) -> ReleaseEventRoutingRecoveryFinishedWebhookPayloadStage:
    if value in RELEASE_EVENT_ROUTING_RECOVERY_FINISHED_WEBHOOK_PAYLOAD_STAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_RECOVERY_FINISHED_WEBHOOK_PAYLOAD_STAGE_VALUES!r}"
    )
