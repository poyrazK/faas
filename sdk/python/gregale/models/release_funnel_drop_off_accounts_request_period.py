from typing import Literal

ReleaseFunnelDropOffAccountsRequestPeriod = Literal["after", "before"]

RELEASE_FUNNEL_DROP_OFF_ACCOUNTS_REQUEST_PERIOD_VALUES: set[ReleaseFunnelDropOffAccountsRequestPeriod] = {
    "after",
    "before",
}


def check_release_funnel_drop_off_accounts_request_period(value: str) -> ReleaseFunnelDropOffAccountsRequestPeriod:
    if value in RELEASE_FUNNEL_DROP_OFF_ACCOUNTS_REQUEST_PERIOD_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_FUNNEL_DROP_OFF_ACCOUNTS_REQUEST_PERIOD_VALUES!r}"
    )
