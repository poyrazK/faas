from typing import Literal

InsightFunnelAccountsRequestSort = Literal["slowest"]

INSIGHT_FUNNEL_ACCOUNTS_REQUEST_SORT_VALUES: set[InsightFunnelAccountsRequestSort] = {
    "slowest",
}


def check_insight_funnel_accounts_request_sort(value: str) -> InsightFunnelAccountsRequestSort:
    if value in INSIGHT_FUNNEL_ACCOUNTS_REQUEST_SORT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INSIGHT_FUNNEL_ACCOUNTS_REQUEST_SORT_VALUES!r}")
