from typing import Literal

PostgresPromotionTimelineCallTool = Literal["gregale_get_postgres_promotion_timeline"]

POSTGRES_PROMOTION_TIMELINE_CALL_TOOL_VALUES: set[PostgresPromotionTimelineCallTool] = {
    "gregale_get_postgres_promotion_timeline",
}


def check_postgres_promotion_timeline_call_tool(value: str) -> PostgresPromotionTimelineCallTool:
    if value in POSTGRES_PROMOTION_TIMELINE_CALL_TOOL_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_TIMELINE_CALL_TOOL_VALUES!r}")
