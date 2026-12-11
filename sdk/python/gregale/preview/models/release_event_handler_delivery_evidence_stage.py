from typing import Literal

ReleaseEventHandlerDeliveryEvidenceStage = Literal["execution", "publish", "routing"]

RELEASE_EVENT_HANDLER_DELIVERY_EVIDENCE_STAGE_VALUES: set[ReleaseEventHandlerDeliveryEvidenceStage] = {
    "execution",
    "publish",
    "routing",
}


def check_release_event_handler_delivery_evidence_stage(value: str) -> ReleaseEventHandlerDeliveryEvidenceStage:
    if value in RELEASE_EVENT_HANDLER_DELIVERY_EVIDENCE_STAGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_HANDLER_DELIVERY_EVIDENCE_STAGE_VALUES!r}"
    )
