from typing import Literal

AppManifestMigrationCheck = Literal["block", "warn"]

APP_MANIFEST_MIGRATION_CHECK_VALUES: set[AppManifestMigrationCheck] = {
    "block",
    "warn",
}


def check_app_manifest_migration_check(value: str) -> AppManifestMigrationCheck:
    if value in APP_MANIFEST_MIGRATION_CHECK_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_MANIFEST_MIGRATION_CHECK_VALUES!r}")
