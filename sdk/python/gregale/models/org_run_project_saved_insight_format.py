from typing import Literal

OrgRunProjectSavedInsightFormat = Literal["csv", "json"]

ORG_RUN_PROJECT_SAVED_INSIGHT_FORMAT_VALUES: set[OrgRunProjectSavedInsightFormat] = {
    "csv",
    "json",
}


def check_org_run_project_saved_insight_format(value: str) -> OrgRunProjectSavedInsightFormat:
    if value in ORG_RUN_PROJECT_SAVED_INSIGHT_FORMAT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ORG_RUN_PROJECT_SAVED_INSIGHT_FORMAT_VALUES!r}")
