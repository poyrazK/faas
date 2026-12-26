from typing import Literal

PostgresPromotionCaptureHistoryItemComparisonOutcome = Literal[
    "insufficient_evidence", "no_slower_queries", "slower_queries"
]

POSTGRES_PROMOTION_CAPTURE_HISTORY_ITEM_COMPARISON_OUTCOME_VALUES: set[
    PostgresPromotionCaptureHistoryItemComparisonOutcome
] = {
    "insufficient_evidence",
    "no_slower_queries",
    "slower_queries",
}


def check_postgres_promotion_capture_history_item_comparison_outcome(
    value: str,
) -> PostgresPromotionCaptureHistoryItemComparisonOutcome:
    if value in POSTGRES_PROMOTION_CAPTURE_HISTORY_ITEM_COMPARISON_OUTCOME_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_CAPTURE_HISTORY_ITEM_COMPARISON_OUTCOME_VALUES!r}"
    )
