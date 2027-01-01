from typing import Literal

ReleaseNotesDeliveryLastChannelState = Literal["delivered", "failed", "pending"]

RELEASE_NOTES_DELIVERY_LAST_CHANNEL_STATE_VALUES: set[ReleaseNotesDeliveryLastChannelState] = {
    "delivered",
    "failed",
    "pending",
}


def check_release_notes_delivery_last_channel_state(value: str) -> ReleaseNotesDeliveryLastChannelState:
    if value in RELEASE_NOTES_DELIVERY_LAST_CHANNEL_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_NOTES_DELIVERY_LAST_CHANNEL_STATE_VALUES!r}")
