from typing import Literal

PostgresMigrationWriterCaseCheck = Literal["legacy_read", "parity", "write"]

POSTGRES_MIGRATION_WRITER_CASE_CHECK_VALUES: set[PostgresMigrationWriterCaseCheck] = {
    "legacy_read",
    "parity",
    "write",
}


def check_postgres_migration_writer_case_check(
    value: str,
) -> PostgresMigrationWriterCaseCheck:
    if value in POSTGRES_MIGRATION_WRITER_CASE_CHECK_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_WRITER_CASE_CHECK_VALUES!r}")
