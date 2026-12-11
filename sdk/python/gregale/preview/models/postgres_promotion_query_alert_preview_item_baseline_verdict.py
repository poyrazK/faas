from typing import Literal

PostgresPromotionQueryAlertPreviewItemBaselineVerdict = Literal["below_threshold", "eligible", "insufficient_evidence"]

POSTGRES_PROMOTION_QUERY_ALERT_PREVIEW_ITEM_BASELINE_VERDICT_VALUES: set[
    PostgresPromotionQueryAlertPreviewItemBaselineVerdict
] = {
    "below_threshold",
    "eligible",
    "insufficient_evidence",
}


def check_postgres_promotion_query_alert_preview_item_baseline_verdict(
    value: str,
) -> PostgresPromotionQueryAlertPreviewItemBaselineVerdict:
    if value in POSTGRES_PROMOTION_QUERY_ALERT_PREVIEW_ITEM_BASELINE_VERDICT_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_QUERY_ALERT_PREVIEW_ITEM_BASELINE_VERDICT_VALUES!r}"
    )
