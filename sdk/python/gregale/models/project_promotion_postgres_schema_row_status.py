from typing import Literal

ProjectPromotionPostgresSchemaRowStatus = Literal["drift", "match", "unknown"]

PROJECT_PROMOTION_POSTGRES_SCHEMA_ROW_STATUS_VALUES: set[ProjectPromotionPostgresSchemaRowStatus] = {
    "drift",
    "match",
    "unknown",
}


def check_project_promotion_postgres_schema_row_status(value: str) -> ProjectPromotionPostgresSchemaRowStatus:
    if value in PROJECT_PROMOTION_POSTGRES_SCHEMA_ROW_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_PROMOTION_POSTGRES_SCHEMA_ROW_STATUS_VALUES!r}"
    )
