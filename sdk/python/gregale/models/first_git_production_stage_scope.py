from typing import Literal

FirstGitProductionStageScope = Literal["default"]

FIRST_GIT_PRODUCTION_STAGE_SCOPE_VALUES: set[FirstGitProductionStageScope] = {
    "default",
}


def check_first_git_production_stage_scope(value: str) -> FirstGitProductionStageScope:
    if value in FIRST_GIT_PRODUCTION_STAGE_SCOPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {FIRST_GIT_PRODUCTION_STAGE_SCOPE_VALUES!r}")
