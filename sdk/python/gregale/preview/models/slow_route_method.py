from typing import Literal

SlowRouteMethod = Literal["DELETE", "GET", "HEAD", "OPTIONS", "OTHER", "PATCH", "POST", "PUT"]

SLOW_ROUTE_METHOD_VALUES: set[SlowRouteMethod] = {
    "DELETE",
    "GET",
    "HEAD",
    "OPTIONS",
    "OTHER",
    "PATCH",
    "POST",
    "PUT",
}


def check_slow_route_method(value: str) -> SlowRouteMethod:
    if value in SLOW_ROUTE_METHOD_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {SLOW_ROUTE_METHOD_VALUES!r}")
