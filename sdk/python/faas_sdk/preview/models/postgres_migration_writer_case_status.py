from typing import Literal

PostgresMigrationWriterCaseStatus = Literal["failed", "not_run", "passed", "unavailable"]

POSTGRES_MIGRATION_WRITER_CASE_STATUS_VALUES: set[PostgresMigrationWriterCaseStatus] = {
    "failed",
    "not_run",
    "passed",
    "unavailable",
}


def check_postgres_migration_writer_case_status(
    value: str,
) -> PostgresMigrationWriterCaseStatus:
    if value in POSTGRES_MIGRATION_WRITER_CASE_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_WRITER_CASE_STATUS_VALUES!r}")
