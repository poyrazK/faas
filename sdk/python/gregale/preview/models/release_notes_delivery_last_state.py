from typing import Literal

ReleaseNotesDeliveryLastState = Literal["sent", "skipped", "waiting"]

RELEASE_NOTES_DELIVERY_LAST_STATE_VALUES: set[ReleaseNotesDeliveryLastState] = {
    "sent",
    "skipped",
    "waiting",
}


def check_release_notes_delivery_last_state(value: str) -> ReleaseNotesDeliveryLastState:
    if value in RELEASE_NOTES_DELIVERY_LAST_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_NOTES_DELIVERY_LAST_STATE_VALUES!r}")
