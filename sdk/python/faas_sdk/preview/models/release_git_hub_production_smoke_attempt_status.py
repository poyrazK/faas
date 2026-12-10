from typing import Literal

ReleaseGitHubProductionSmokeAttemptStatus = Literal["failed", "passed", "running"]

RELEASE_GIT_HUB_PRODUCTION_SMOKE_ATTEMPT_STATUS_VALUES: set[ReleaseGitHubProductionSmokeAttemptStatus] = {
    "failed",
    "passed",
    "running",
}


def check_release_git_hub_production_smoke_attempt_status(value: str) -> ReleaseGitHubProductionSmokeAttemptStatus:
    if value in RELEASE_GIT_HUB_PRODUCTION_SMOKE_ATTEMPT_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_GIT_HUB_PRODUCTION_SMOKE_ATTEMPT_STATUS_VALUES!r}"
    )
