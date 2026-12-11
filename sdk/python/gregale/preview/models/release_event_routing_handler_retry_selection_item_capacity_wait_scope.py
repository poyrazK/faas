from typing import Literal

ReleaseEventRoutingHandlerRetrySelectionItemCapacityWaitScope = Literal["account", "app", "consumer"]

RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_CAPACITY_WAIT_SCOPE_VALUES: set[
    ReleaseEventRoutingHandlerRetrySelectionItemCapacityWaitScope
] = {
    "account",
    "app",
    "consumer",
}


def check_release_event_routing_handler_retry_selection_item_capacity_wait_scope(
    value: str,
) -> ReleaseEventRoutingHandlerRetrySelectionItemCapacityWaitScope:
    if value in RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_CAPACITY_WAIT_SCOPE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_CAPACITY_WAIT_SCOPE_VALUES!r}"
    )
