from typing import Literal

ReleaseEventRoutingRecoveryFinishedWebhookPayloadOutcome = Literal[
    "cancelled",
    "dead_lettered",
    "expired",
    "failed",
    "filtered",
    "succeeded",
    "superseded",
]

RELEASE_EVENT_ROUTING_RECOVERY_FINISHED_WEBHOOK_PAYLOAD_OUTCOME_VALUES: set[
    ReleaseEventRoutingRecoveryFinishedWebhookPayloadOutcome
] = {
    "cancelled",
    "dead_lettered",
    "expired",
    "failed",
    "filtered",
    "succeeded",
    "superseded",
}


def check_release_event_routing_recovery_finished_webhook_payload_outcome(
    value: str,
) -> ReleaseEventRoutingRecoveryFinishedWebhookPayloadOutcome:
    if value in RELEASE_EVENT_ROUTING_RECOVERY_FINISHED_WEBHOOK_PAYLOAD_OUTCOME_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_RECOVERY_FINISHED_WEBHOOK_PAYLOAD_OUTCOME_VALUES!r}"
    )
