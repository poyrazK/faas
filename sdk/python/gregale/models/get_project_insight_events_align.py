from typing import Literal

GetProjectInsightEventsAlign = Literal["calendar"]

GET_PROJECT_INSIGHT_EVENTS_ALIGN_VALUES: set[GetProjectInsightEventsAlign] = {
    "calendar",
}


def check_get_project_insight_events_align(value: str) -> GetProjectInsightEventsAlign:
    if value in GET_PROJECT_INSIGHT_EVENTS_ALIGN_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_PROJECT_INSIGHT_EVENTS_ALIGN_VALUES!r}")
