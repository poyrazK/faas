from typing import Literal

GitHubReleaseCheckEvidenceStatus = Literal["failed", "passed", "pending", "unavailable"]

GIT_HUB_RELEASE_CHECK_EVIDENCE_STATUS_VALUES: set[GitHubReleaseCheckEvidenceStatus] = {
    "failed",
    "passed",
    "pending",
    "unavailable",
}


def check_git_hub_release_check_evidence_status(value: str) -> GitHubReleaseCheckEvidenceStatus:
    if value in GIT_HUB_RELEASE_CHECK_EVIDENCE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GIT_HUB_RELEASE_CHECK_EVIDENCE_STATUS_VALUES!r}")
