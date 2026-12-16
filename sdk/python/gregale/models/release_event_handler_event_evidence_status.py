from typing import Literal

ReleaseEventHandlerEventEvidenceStatus = Literal["failed", "passed", "pending"]

RELEASE_EVENT_HANDLER_EVENT_EVIDENCE_STATUS_VALUES: set[ReleaseEventHandlerEventEvidenceStatus] = {
    "failed",
    "passed",
    "pending",
}


def check_release_event_handler_event_evidence_status(value: str) -> ReleaseEventHandlerEventEvidenceStatus:
    if value in RELEASE_EVENT_HANDLER_EVENT_EVIDENCE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_HANDLER_EVENT_EVIDENCE_STATUS_VALUES!r}"
    )
