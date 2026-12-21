from typing import Literal

OrgGetProjectInsightEventsUnit = Literal["customer", "subject"]

ORG_GET_PROJECT_INSIGHT_EVENTS_UNIT_VALUES: set[OrgGetProjectInsightEventsUnit] = {
    "customer",
    "subject",
}


def check_org_get_project_insight_events_unit(value: str) -> OrgGetProjectInsightEventsUnit:
    if value in ORG_GET_PROJECT_INSIGHT_EVENTS_UNIT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ORG_GET_PROJECT_INSIGHT_EVENTS_UNIT_VALUES!r}")
