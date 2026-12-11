from typing import Literal

ReleaseEventRoutingRecoveryStatusItemStatus = Literal[
    "handler_pending", "handler_terminal", "routing_pending", "routing_retryable", "routing_terminal", "unknown"
]

RELEASE_EVENT_ROUTING_RECOVERY_STATUS_ITEM_STATUS_VALUES: set[ReleaseEventRoutingRecoveryStatusItemStatus] = {
    "handler_pending",
    "handler_terminal",
    "routing_pending",
    "routing_retryable",
    "routing_terminal",
    "unknown",
}


def check_release_event_routing_recovery_status_item_status(value: str) -> ReleaseEventRoutingRecoveryStatusItemStatus:
    if value in RELEASE_EVENT_ROUTING_RECOVERY_STATUS_ITEM_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_RECOVERY_STATUS_ITEM_STATUS_VALUES!r}"
    )
