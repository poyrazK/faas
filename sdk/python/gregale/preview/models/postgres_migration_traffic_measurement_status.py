from typing import Literal

PostgresMigrationTrafficMeasurementStatus = Literal["measured", "not_measured", "unavailable", "waiting_for_rehearsal"]

POSTGRES_MIGRATION_TRAFFIC_MEASUREMENT_STATUS_VALUES: set[PostgresMigrationTrafficMeasurementStatus] = {
    "measured",
    "not_measured",
    "unavailable",
    "waiting_for_rehearsal",
}


def check_postgres_migration_traffic_measurement_status(value: str) -> PostgresMigrationTrafficMeasurementStatus:
    if value in POSTGRES_MIGRATION_TRAFFIC_MEASUREMENT_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_MEASUREMENT_STATUS_VALUES!r}"
    )
