from typing import Literal

ReleaseEventRoutingHandlerRetrySelectionSummaryStatus = Literal["finished", "in_progress"]

RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_SUMMARY_STATUS_VALUES: set[
    ReleaseEventRoutingHandlerRetrySelectionSummaryStatus
] = {
    "finished",
    "in_progress",
}


def check_release_event_routing_handler_retry_selection_summary_status(
    value: str,
) -> ReleaseEventRoutingHandlerRetrySelectionSummaryStatus:
    if value in RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_SUMMARY_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_HANDLER_RETRY_SELECTION_SUMMARY_STATUS_VALUES!r}"
    )
