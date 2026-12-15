from typing import Literal

ReleaseGitHubProductionSmokeStatus = Literal["awaiting_run", "failed", "passed", "running"]

RELEASE_GIT_HUB_PRODUCTION_SMOKE_STATUS_VALUES: set[ReleaseGitHubProductionSmokeStatus] = {
    "awaiting_run",
    "failed",
    "passed",
    "running",
}


def check_release_git_hub_production_smoke_status(value: str) -> ReleaseGitHubProductionSmokeStatus:
    if value in RELEASE_GIT_HUB_PRODUCTION_SMOKE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_GIT_HUB_PRODUCTION_SMOKE_STATUS_VALUES!r}")
