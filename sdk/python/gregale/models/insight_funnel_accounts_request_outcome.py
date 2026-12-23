from typing import Literal

InsightFunnelAccountsRequestOutcome = Literal["missing_next", "reached"]

INSIGHT_FUNNEL_ACCOUNTS_REQUEST_OUTCOME_VALUES: set[InsightFunnelAccountsRequestOutcome] = {
    "missing_next",
    "reached",
}


def check_insight_funnel_accounts_request_outcome(value: str) -> InsightFunnelAccountsRequestOutcome:
    if value in INSIGHT_FUNNEL_ACCOUNTS_REQUEST_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INSIGHT_FUNNEL_ACCOUNTS_REQUEST_OUTCOME_VALUES!r}")
