from typing import Literal

PreflightServiceKind = Literal["build", "datastore", "image", "proxy"]

PREFLIGHT_SERVICE_KIND_VALUES: set[PreflightServiceKind] = {
    "build",
    "datastore",
    "image",
    "proxy",
}


def check_preflight_service_kind(value: str) -> PreflightServiceKind:
    if value in PREFLIGHT_SERVICE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PREFLIGHT_SERVICE_KIND_VALUES!r}")
