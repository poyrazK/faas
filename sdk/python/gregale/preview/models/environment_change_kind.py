from typing import Literal

EnvironmentChangeKind = Literal["config", "deploy", "rollback", "routing", "scaling"]

ENVIRONMENT_CHANGE_KIND_VALUES: set[EnvironmentChangeKind] = {
    "config",
    "deploy",
    "rollback",
    "routing",
    "scaling",
}


def check_environment_change_kind(value: str) -> EnvironmentChangeKind:
    if value in ENVIRONMENT_CHANGE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {ENVIRONMENT_CHANGE_KIND_VALUES!r}")
