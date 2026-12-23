from typing import Literal

AnalyticsDashboardFixRetentionFollowUpDays = Literal[1, 3, 7]

ANALYTICS_DASHBOARD_FIX_RETENTION_FOLLOW_UP_DAYS_VALUES: set[AnalyticsDashboardFixRetentionFollowUpDays] = {
    1,
    3,
    7,
}


def check_analytics_dashboard_fix_retention_follow_up_days(value: int) -> AnalyticsDashboardFixRetentionFollowUpDays:
    if value in ANALYTICS_DASHBOARD_FIX_RETENTION_FOLLOW_UP_DAYS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ANALYTICS_DASHBOARD_FIX_RETENTION_FOLLOW_UP_DAYS_VALUES!r}"
    )
