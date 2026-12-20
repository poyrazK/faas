from typing import Literal

FirstGitProductionActivationVisibility = Literal["internal", "public"]

FIRST_GIT_PRODUCTION_ACTIVATION_VISIBILITY_VALUES: set[FirstGitProductionActivationVisibility] = {
    "internal",
    "public",
}


def check_first_git_production_activation_visibility(value: str) -> FirstGitProductionActivationVisibility:
    if value in FIRST_GIT_PRODUCTION_ACTIVATION_VISIBILITY_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {FIRST_GIT_PRODUCTION_ACTIVATION_VISIBILITY_VALUES!r}"
    )
