from typing import Literal

ProjectReleaseEffectiveConfigKeyFromOrigin = Literal["app", "project_environment"]

PROJECT_RELEASE_EFFECTIVE_CONFIG_KEY_FROM_ORIGIN_VALUES: set[ProjectReleaseEffectiveConfigKeyFromOrigin] = {
    "app",
    "project_environment",
}


def check_project_release_effective_config_key_from_origin(value: str) -> ProjectReleaseEffectiveConfigKeyFromOrigin:
    if value in PROJECT_RELEASE_EFFECTIVE_CONFIG_KEY_FROM_ORIGIN_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_EFFECTIVE_CONFIG_KEY_FROM_ORIGIN_VALUES!r}"
    )
