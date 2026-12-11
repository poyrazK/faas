from typing import Literal

PostgresMigrationPullRequestStatus = Literal[
    "blocked",
    "checking",
    "expired",
    "failed",
    "inactive",
    "passed",
    "queued",
    "running",
    "skipped",
    "stale",
    "unverified",
    "waiting",
]

POSTGRES_MIGRATION_PULL_REQUEST_STATUS_VALUES: set[PostgresMigrationPullRequestStatus] = {
    "blocked",
    "checking",
    "expired",
    "failed",
    "inactive",
    "passed",
    "queued",
    "running",
    "skipped",
    "stale",
    "unverified",
    "waiting",
}


def check_postgres_migration_pull_request_status(value: str) -> PostgresMigrationPullRequestStatus:
    if value in POSTGRES_MIGRATION_PULL_REQUEST_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_PULL_REQUEST_STATUS_VALUES!r}")
