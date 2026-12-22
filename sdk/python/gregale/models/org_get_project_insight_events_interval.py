from typing import Literal

OrgGetProjectInsightEventsInterval = Literal["day", "hour", "week"]

ORG_GET_PROJECT_INSIGHT_EVENTS_INTERVAL_VALUES: set[OrgGetProjectInsightEventsInterval] = {
    "day",
    "hour",
    "week",
}


def check_org_get_project_insight_events_interval(value: str) -> OrgGetProjectInsightEventsInterval:
    if value in ORG_GET_PROJECT_INSIGHT_EVENTS_INTERVAL_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ORG_GET_PROJECT_INSIGHT_EVENTS_INTERVAL_VALUES!r}")
