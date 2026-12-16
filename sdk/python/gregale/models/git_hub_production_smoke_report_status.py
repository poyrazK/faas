from typing import Literal

GitHubProductionSmokeReportStatus = Literal["failed", "passed", "running"]

GIT_HUB_PRODUCTION_SMOKE_REPORT_STATUS_VALUES: set[GitHubProductionSmokeReportStatus] = {
    "failed",
    "passed",
    "running",
}


def check_git_hub_production_smoke_report_status(value: str) -> GitHubProductionSmokeReportStatus:
    if value in GIT_HUB_PRODUCTION_SMOKE_REPORT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GIT_HUB_PRODUCTION_SMOKE_REPORT_STATUS_VALUES!r}")
