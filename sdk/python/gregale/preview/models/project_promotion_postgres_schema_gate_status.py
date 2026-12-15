from typing import Literal

ProjectPromotionPostgresSchemaGateStatus = Literal["drift", "match", "unknown"]

PROJECT_PROMOTION_POSTGRES_SCHEMA_GATE_STATUS_VALUES: set[ProjectPromotionPostgresSchemaGateStatus] = {
    "drift",
    "match",
    "unknown",
}


def check_project_promotion_postgres_schema_gate_status(value: str) -> ProjectPromotionPostgresSchemaGateStatus:
    if value in PROJECT_PROMOTION_POSTGRES_SCHEMA_GATE_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_PROMOTION_POSTGRES_SCHEMA_GATE_STATUS_VALUES!r}"
    )
