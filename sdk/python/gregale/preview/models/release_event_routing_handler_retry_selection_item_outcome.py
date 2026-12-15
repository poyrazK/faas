from typing import Literal

ReleaseEventRoutingHandlerRetrySelectionItemOutcome = Literal[
    "cancelled", "failed", "in_progress", "skipped", "succeeded", "unavailable"
]

RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_OUTCOME_VALUES: set[
    ReleaseEventRoutingHandlerRetrySelectionItemOutcome
] = {
    "cancelled",
    "failed",
    "in_progress",
    "skipped",
    "succeeded",
    "unavailable",
}


def check_release_event_routing_handler_retry_selection_item_outcome(
    value: str,
) -> ReleaseEventRoutingHandlerRetrySelectionItemOutcome:
    if value in RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_OUTCOME_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_ITEM_OUTCOME_VALUES!r}"
    )
