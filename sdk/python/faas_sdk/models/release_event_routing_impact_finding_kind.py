from typing import Literal

ReleaseEventRoutingImpactFindingKind = Literal["extra_subscriber", "missed_subscriber", "unverified"]

RELEASE_EVENT_ROUTING_IMPACT_FINDING_KIND_VALUES: set[ReleaseEventRoutingImpactFindingKind] = {
    "extra_subscriber",
    "missed_subscriber",
    "unverified",
}


def check_release_event_routing_impact_finding_kind(
    value: str,
) -> ReleaseEventRoutingImpactFindingKind:
    if value in RELEASE_EVENT_ROUTING_IMPACT_FINDING_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_IMPACT_FINDING_KIND_VALUES!r}")
