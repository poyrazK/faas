from typing import Literal

CreatePostgresDatabaseTaskRequestMode = Literal["read", "write"]

CREATE_POSTGRES_DATABASE_TASK_REQUEST_MODE_VALUES: set[CreatePostgresDatabaseTaskRequestMode] = {
    "read",
    "write",
}


def check_create_postgres_database_task_request_mode(value: str) -> CreatePostgresDatabaseTaskRequestMode:
    if value in CREATE_POSTGRES_DATABASE_TASK_REQUEST_MODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {CREATE_POSTGRES_DATABASE_TASK_REQUEST_MODE_VALUES!r}"
    )
