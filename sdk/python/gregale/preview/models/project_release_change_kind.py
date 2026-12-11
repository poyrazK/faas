from typing import Literal

ProjectReleaseChangeKind = Literal["activation", "config", "flag", "gateway", "sealed", "workload_config"]

PROJECT_RELEASE_CHANGE_KIND_VALUES: set[ProjectReleaseChangeKind] = {
    "activation",
    "config",
    "flag",
    "gateway",
    "sealed",
    "workload_config",
}


def check_project_release_change_kind(value: str) -> ProjectReleaseChangeKind:
    if value in PROJECT_RELEASE_CHANGE_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_CHANGE_KIND_VALUES!r}")
