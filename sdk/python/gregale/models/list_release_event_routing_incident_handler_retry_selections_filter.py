from typing import Literal

ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter = Literal[
    "failed", "in_progress", "needs_attention", "unavailable"
]

LIST_RELEASE_EVENT_ROUTING_INCIDENT_HANDLER_RETRY_SELECTIONS_FILTER_VALUES: set[
    ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter
] = {
    "failed",
    "in_progress",
    "needs_attention",
    "unavailable",
}


def check_list_release_event_routing_incident_handler_retry_selections_filter(
    value: str,
) -> ListReleaseEventRoutingIncidentHandlerRetrySelectionsFilter:
    if value in LIST_RELEASE_EVENT_ROUTING_INCIDENT_HANDLER_RETRY_SELECTIONS_FILTER_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {LIST_RELEASE_EVENT_ROUTING_INCIDENT_HANDLER_RETRY_SELECTIONS_FILTER_VALUES!r}"
    )
