from typing import Literal

PostgresPromotionQueryIncidentCallTool = Literal["gregale_get_postgres_incident"]

POSTGRES_PROMOTION_QUERY_INCIDENT_CALL_TOOL_VALUES: set[PostgresPromotionQueryIncidentCallTool] = {
    "gregale_get_postgres_incident",
}


def check_postgres_promotion_query_incident_call_tool(value: str) -> PostgresPromotionQueryIncidentCallTool:
    if value in POSTGRES_PROMOTION_QUERY_INCIDENT_CALL_TOOL_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_QUERY_INCIDENT_CALL_TOOL_VALUES!r}"
    )
