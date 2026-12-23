from typing import Literal

InsightRetentionAccountsRequestOutcome = Literal["missed", "returned"]

INSIGHT_RETENTION_ACCOUNTS_REQUEST_OUTCOME_VALUES: set[InsightRetentionAccountsRequestOutcome] = {
    "missed",
    "returned",
}


def check_insight_retention_accounts_request_outcome(value: str) -> InsightRetentionAccountsRequestOutcome:
    if value in INSIGHT_RETENTION_ACCOUNTS_REQUEST_OUTCOME_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {INSIGHT_RETENTION_ACCOUNTS_REQUEST_OUTCOME_VALUES!r}"
    )
