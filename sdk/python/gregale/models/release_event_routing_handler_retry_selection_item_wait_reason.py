from typing import Literal

ReleaseEventRoutingHandlerRetrySelectionItemWaitReason = Literal["delivery_capacity", "retry_backoff"]

RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_WAIT_REASON_VALUES: set[
    ReleaseEventRoutingHandlerRetrySelectionItemWaitReason
] = {
    "delivery_capacity",
    "retry_backoff",
}


def check_release_event_routing_handler_retry_selection_item_wait_reason(
    value: str,
) -> ReleaseEventRoutingHandlerRetrySelectionItemWaitReason:
    if value in RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_WAIT_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_WAIT_REASON_VALUES!r}"
    )
