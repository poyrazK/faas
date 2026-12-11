from typing import Literal

ReleaseEventHandlerDeliveryEvidenceStatus = Literal[
    "awaiting_acknowledgment", "failed", "passed", "pending", "running", "timed_out"
]

RELEASE_EVENT_HANDLER_DELIVERY_EVIDENCE_STATUS_VALUES: set[ReleaseEventHandlerDeliveryEvidenceStatus] = {
    "awaiting_acknowledgment",
    "failed",
    "passed",
    "pending",
    "running",
    "timed_out",
}


def check_release_event_handler_delivery_evidence_status(value: str) -> ReleaseEventHandlerDeliveryEvidenceStatus:
    if value in RELEASE_EVENT_HANDLER_DELIVERY_EVIDENCE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_HANDLER_DELIVERY_EVIDENCE_STATUS_VALUES!r}"
    )
