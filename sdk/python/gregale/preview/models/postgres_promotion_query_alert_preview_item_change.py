from typing import Literal

PostgresPromotionQueryAlertPreviewItemChange = Literal[
    "insufficient_evidence", "newly_eligible", "no_longer_eligible", "unchanged"
]

POSTGRES_PROMOTION_QUERY_ALERT_PREVIEW_ITEM_CHANGE_VALUES: set[PostgresPromotionQueryAlertPreviewItemChange] = {
    "insufficient_evidence",
    "newly_eligible",
    "no_longer_eligible",
    "unchanged",
}


def check_postgres_promotion_query_alert_preview_item_change(
    value: str,
) -> PostgresPromotionQueryAlertPreviewItemChange:
    if value in POSTGRES_PROMOTION_QUERY_ALERT_PREVIEW_ITEM_CHANGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_QUERY_ALERT_PREVIEW_ITEM_CHANGE_VALUES!r}"
    )
