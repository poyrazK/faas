from typing import Literal

ProjectReleaseImpactTimelineBaselineMembership = Literal["complete", "unavailable"]

PROJECT_RELEASE_IMPACT_TIMELINE_BASELINE_MEMBERSHIP_VALUES: set[
    ProjectReleaseImpactTimelineBaselineMembership
] = {
    "complete",
    "unavailable",
}


def check_project_release_impact_timeline_baseline_membership(
    value: str,
) -> ProjectReleaseImpactTimelineBaselineMembership:
    if value in PROJECT_RELEASE_IMPACT_TIMELINE_BASELINE_MEMBERSHIP_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_IMPACT_TIMELINE_BASELINE_MEMBERSHIP_VALUES!r}"
    )
