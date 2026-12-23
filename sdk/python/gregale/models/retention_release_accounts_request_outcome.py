from typing import Literal

RetentionReleaseAccountsRequestOutcome = Literal["missed", "returned"]

RETENTION_RELEASE_ACCOUNTS_REQUEST_OUTCOME_VALUES: set[RetentionReleaseAccountsRequestOutcome] = {
    "missed",
    "returned",
}


def check_retention_release_accounts_request_outcome(value: str) -> RetentionReleaseAccountsRequestOutcome:
    if value in RETENTION_RELEASE_ACCOUNTS_REQUEST_OUTCOME_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RETENTION_RELEASE_ACCOUNTS_REQUEST_OUTCOME_VALUES!r}"
    )
