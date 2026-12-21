from typing import Literal

OrgGetProjectInsightEventsAlign = Literal["calendar"]

ORG_GET_PROJECT_INSIGHT_EVENTS_ALIGN_VALUES: set[OrgGetProjectInsightEventsAlign] = {
    "calendar",
}


def check_org_get_project_insight_events_align(value: str) -> OrgGetProjectInsightEventsAlign:
    if value in ORG_GET_PROJECT_INSIGHT_EVENTS_ALIGN_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ORG_GET_PROJECT_INSIGHT_EVENTS_ALIGN_VALUES!r}")
