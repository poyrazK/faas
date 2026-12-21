from typing import Literal

RolloutOutcomeWebhookPayloadStatus = Literal["aborted", "failed", "verified"]

ROLLOUT_OUTCOME_WEBHOOK_PAYLOAD_STATUS_VALUES: set[RolloutOutcomeWebhookPayloadStatus] = {
    "aborted",
    "failed",
    "verified",
}


def check_rollout_outcome_webhook_payload_status(value: str) -> RolloutOutcomeWebhookPayloadStatus:
    if value in ROLLOUT_OUTCOME_WEBHOOK_PAYLOAD_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROLLOUT_OUTCOME_WEBHOOK_PAYLOAD_STATUS_VALUES!r}")
