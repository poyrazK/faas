from typing import Literal

ReleaseEventRoutingHandlerRetryItemRecoveryStatus = Literal["needs_attention", "pending", "recovered"]

RELEASE_EVENT_ROUTING_HANDLER_RETRY_ITEM_RECOVERY_STATUS_VALUES: set[
    ReleaseEventRoutingHandlerRetryItemRecoveryStatus
] = {
    "needs_attention",
    "pending",
    "recovered",
}


def check_release_event_routing_handler_retry_item_recovery_status(
    value: str,
) -> ReleaseEventRoutingHandlerRetryItemRecoveryStatus:
    if value in RELEASE_EVENT_ROUTING_HANDLER_RETRY_ITEM_RECOVERY_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_HANDLER_RETRY_ITEM_RECOVERY_STATUS_VALUES!r}"
    )
