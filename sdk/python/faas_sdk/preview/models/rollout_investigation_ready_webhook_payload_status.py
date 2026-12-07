from typing import Literal

RolloutInvestigationReadyWebhookPayloadStatus = Literal["complete", "partial"]

ROLLOUT_INVESTIGATION_READY_WEBHOOK_PAYLOAD_STATUS_VALUES: set[
    RolloutInvestigationReadyWebhookPayloadStatus
] = {
    "complete",
    "partial",
}


def check_rollout_investigation_ready_webhook_payload_status(
    value: str,
) -> RolloutInvestigationReadyWebhookPayloadStatus:
    if value in ROLLOUT_INVESTIGATION_READY_WEBHOOK_PAYLOAD_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ROLLOUT_INVESTIGATION_READY_WEBHOOK_PAYLOAD_STATUS_VALUES!r}"
    )
