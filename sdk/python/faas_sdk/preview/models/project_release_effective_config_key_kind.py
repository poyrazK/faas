from typing import Literal

ProjectReleaseEffectiveConfigKeyKind = Literal["added", "changed", "masked", "removed", "source_changed", "unknown"]

PROJECT_RELEASE_EFFECTIVE_CONFIG_KEY_KIND_VALUES: set[ProjectReleaseEffectiveConfigKeyKind] = {
    "added",
    "changed",
    "masked",
    "removed",
    "source_changed",
    "unknown",
}


def check_project_release_effective_config_key_kind(value: str) -> ProjectReleaseEffectiveConfigKeyKind:
    if value in PROJECT_RELEASE_EFFECTIVE_CONFIG_KEY_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PROJECT_RELEASE_EFFECTIVE_CONFIG_KEY_KIND_VALUES!r}")
