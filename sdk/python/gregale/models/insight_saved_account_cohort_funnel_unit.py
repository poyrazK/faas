from typing import Literal

InsightSavedAccountCohortFunnelUnit = Literal["customer", "subject"]

INSIGHT_SAVED_ACCOUNT_COHORT_FUNNEL_UNIT_VALUES: set[InsightSavedAccountCohortFunnelUnit] = {
    "customer",
    "subject",
}


def check_insight_saved_account_cohort_funnel_unit(value: str) -> InsightSavedAccountCohortFunnelUnit:
    if value in INSIGHT_SAVED_ACCOUNT_COHORT_FUNNEL_UNIT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {INSIGHT_SAVED_ACCOUNT_COHORT_FUNNEL_UNIT_VALUES!r}")
