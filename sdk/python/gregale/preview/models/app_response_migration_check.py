from typing import Literal

AppResponseMigrationCheck = Literal["block", "warn"]

APP_RESPONSE_MIGRATION_CHECK_VALUES: set[AppResponseMigrationCheck] = {
    "block",
    "warn",
}


def check_app_response_migration_check(value: str) -> AppResponseMigrationCheck:
    if value in APP_RESPONSE_MIGRATION_CHECK_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_RESPONSE_MIGRATION_CHECK_VALUES!r}")
