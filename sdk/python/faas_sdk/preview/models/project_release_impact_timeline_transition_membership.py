from typing import Literal

ProjectReleaseImpactTimelineTransitionMembership = Literal[
    "complete", "partial", "unavailable"
]

PROJECT_RELEASE_IMPACT_TIMELINE_TRANSITION_MEMBERSHIP_VALUES: set[
    ProjectReleaseImpactTimelineTransitionMembership
] = {
    "complete",
    "partial",
    "unavailable",
}


def check_project_release_impact_timeline_transition_membership(
    value: str,
) -> ProjectReleaseImpactTimelineTransitionMembership:
    if value in PROJECT_RELEASE_IMPACT_TIMELINE_TRANSITION_MEMBERSHIP_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_IMPACT_TIMELINE_TRANSITION_MEMBERSHIP_VALUES!r}"
    )
