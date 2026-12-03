from typing import Literal

ReleaseEventRoutingImpactCoverage = Literal["complete", "partial", "unavailable"]

RELEASE_EVENT_ROUTING_IMPACT_COVERAGE_VALUES: set[ReleaseEventRoutingImpactCoverage] = {
    "complete",
    "partial",
    "unavailable",
}


def check_release_event_routing_impact_coverage(
    value: str,
) -> ReleaseEventRoutingImpactCoverage:
    if value in RELEASE_EVENT_ROUTING_IMPACT_COVERAGE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_IMPACT_COVERAGE_VALUES!r}")
