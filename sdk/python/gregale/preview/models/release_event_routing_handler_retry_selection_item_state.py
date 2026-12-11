from typing import Literal

ReleaseEventRoutingHandlerRetrySelectionItemState = Literal["already_linked", "pending", "queued", "skipped", "waiting"]

RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_STATE_VALUES: set[
    ReleaseEventRoutingHandlerRetrySelectionItemState
] = {
    "already_linked",
    "pending",
    "queued",
    "skipped",
    "waiting",
}


def check_release_event_routing_handler_retry_selection_item_state(
    value: str,
) -> ReleaseEventRoutingHandlerRetrySelectionItemState:
    if value in RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_STATE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_STATE_VALUES!r}"
    )
