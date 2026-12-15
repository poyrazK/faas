from typing import Literal

PostgresPromotionQueryAlertPreviewBaselineSource = Literal["defaults", "saved_policy"]

POSTGRES_PROMOTION_QUERY_ALERT_PREVIEW_BASELINE_SOURCE_VALUES: set[PostgresPromotionQueryAlertPreviewBaselineSource] = {
    "defaults",
    "saved_policy",
}


def check_postgres_promotion_query_alert_preview_baseline_source(
    value: str,
) -> PostgresPromotionQueryAlertPreviewBaselineSource:
    if value in POSTGRES_PROMOTION_QUERY_ALERT_PREVIEW_BASELINE_SOURCE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_QUERY_ALERT_PREVIEW_BASELINE_SOURCE_VALUES!r}"
    )
