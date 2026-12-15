from typing import Literal

PostgresDatabaseTaskMode = Literal["read", "write"]

POSTGRES_DATABASE_TASK_MODE_VALUES: set[PostgresDatabaseTaskMode] = {
    "read",
    "write",
}


def check_postgres_database_task_mode(value: str) -> PostgresDatabaseTaskMode:
    if value in POSTGRES_DATABASE_TASK_MODE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {POSTGRES_DATABASE_TASK_MODE_VALUES!r}")
