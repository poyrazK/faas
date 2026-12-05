from typing import Literal

RouteTrafficReleaseMarkerKind = Literal["created", "promoted", "rollout_started"]

ROUTE_TRAFFIC_RELEASE_MARKER_KIND_VALUES: set[RouteTrafficReleaseMarkerKind] = {
    "created",
    "promoted",
    "rollout_started",
}


def check_route_traffic_release_marker_kind(value: str) -> RouteTrafficReleaseMarkerKind:
    if value in ROUTE_TRAFFIC_RELEASE_MARKER_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ROUTE_TRAFFIC_RELEASE_MARKER_KIND_VALUES!r}")
