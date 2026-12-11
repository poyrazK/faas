from typing import Literal

ProjectReleaseEffectiveConfigKeyToOrigin = Literal["app", "project_environment"]

PROJECT_RELEASE_EFFECTIVE_CONFIG_KEY_TO_ORIGIN_VALUES: set[ProjectReleaseEffectiveConfigKeyToOrigin] = {
    "app",
    "project_environment",
}


def check_project_release_effective_config_key_to_origin(value: str) -> ProjectReleaseEffectiveConfigKeyToOrigin:
    if value in PROJECT_RELEASE_EFFECTIVE_CONFIG_KEY_TO_ORIGIN_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_EFFECTIVE_CONFIG_KEY_TO_ORIGIN_VALUES!r}"
    )
