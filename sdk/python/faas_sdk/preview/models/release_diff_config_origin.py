from typing import Literal

ReleaseDiffConfigOrigin = Literal["app", "project_environment"]

RELEASE_DIFF_CONFIG_ORIGIN_VALUES: set[ReleaseDiffConfigOrigin] = {
    "app",
    "project_environment",
}


def check_release_diff_config_origin(value: str) -> ReleaseDiffConfigOrigin:
    if value in RELEASE_DIFF_CONFIG_ORIGIN_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_CONFIG_ORIGIN_VALUES!r}")
