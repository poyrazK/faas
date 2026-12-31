from typing import Literal

UpdateAppRequestMigrationCheckType3Type1 = Literal["block", "warn"]

UPDATE_APP_REQUEST_MIGRATION_CHECK_TYPE_3_TYPE_1_VALUES: set[UpdateAppRequestMigrationCheckType3Type1] = {
    "block",
    "warn",
}


def check_update_app_request_migration_check_type_3_type_1(value: str) -> UpdateAppRequestMigrationCheckType3Type1:
    if value in UPDATE_APP_REQUEST_MIGRATION_CHECK_TYPE_3_TYPE_1_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {UPDATE_APP_REQUEST_MIGRATION_CHECK_TYPE_3_TYPE_1_VALUES!r}"
    )
