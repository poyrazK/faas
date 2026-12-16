from typing import Literal

SaveAppRouteReleaseVerdictScope = Literal["default"]

SAVE_APP_ROUTE_RELEASE_VERDICT_SCOPE_VALUES: set[SaveAppRouteReleaseVerdictScope] = {
    "default",
}


def check_save_app_route_release_verdict_scope(value: str) -> SaveAppRouteReleaseVerdictScope:
    if value in SAVE_APP_ROUTE_RELEASE_VERDICT_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SAVE_APP_ROUTE_RELEASE_VERDICT_SCOPE_VALUES!r}")
