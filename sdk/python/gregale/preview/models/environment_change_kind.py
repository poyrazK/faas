from typing import Literal

EnvironmentChangeKind = Literal["deploy"]

ENVIRONMENT_CHANGE_KIND_VALUES: set[EnvironmentChangeKind] = {
    "deploy",
}


def check_environment_change_kind(value: str) -> EnvironmentChangeKind:
    if value in ENVIRONMENT_CHANGE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ENVIRONMENT_CHANGE_KIND_VALUES!r}")
