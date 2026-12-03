from typing import Literal

ReleaseEventRoutingReceiptWatchStatus = Literal[
    "eligible_for_recovery",
    "receipt_expired",
    "receipt_unavailable",
    "verified_delivery",
    "watching",
]

RELEASE_EVENT_ROUTING_RECEIPT_WATCH_STATUS_VALUES: set[ReleaseEventRoutingReceiptWatchStatus] = {
    "eligible_for_recovery",
    "receipt_expired",
    "receipt_unavailable",
    "verified_delivery",
    "watching",
}


def check_release_event_routing_receipt_watch_status(
    value: str,
) -> ReleaseEventRoutingReceiptWatchStatus:
    if value in RELEASE_EVENT_ROUTING_RECEIPT_WATCH_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_RECEIPT_WATCH_STATUS_VALUES!r}"
    )
