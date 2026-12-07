from typing import Literal

PostgresMigrationWriterCompatibilityStatus = Literal[
    "blocked", "failed", "incomplete", "not_configured", "passed", "pending"
]

POSTGRES_MIGRATION_WRITER_COMPATIBILITY_STATUS_VALUES: set[PostgresMigrationWriterCompatibilityStatus] = {
    "blocked",
    "failed",
    "incomplete",
    "not_configured",
    "passed",
    "pending",
}


def check_postgres_migration_writer_compatibility_status(
    value: str,
) -> PostgresMigrationWriterCompatibilityStatus:
    if value in POSTGRES_MIGRATION_WRITER_COMPATIBILITY_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_WRITER_COMPATIBILITY_STATUS_VALUES!r}"
    )
