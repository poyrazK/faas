from typing import Literal

ReleaseEventRoutingHandlerRetrySelectionItemReason = Literal[
    "attempt_changed", "authorization_changed", "target_unavailable"
]

RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_REASON_VALUES: set[
    ReleaseEventRoutingHandlerRetrySelectionItemReason
] = {
    "attempt_changed",
    "authorization_changed",
    "target_unavailable",
}


def check_release_event_routing_handler_retry_selection_item_reason(
    value: str,
) -> ReleaseEventRoutingHandlerRetrySelectionItemReason:
    if value in RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_REASON_VALUES!r}"
    )
