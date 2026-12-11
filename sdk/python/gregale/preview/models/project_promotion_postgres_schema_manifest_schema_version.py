from typing import Literal

ProjectPromotionPostgresSchemaManifestSchemaVersion = Literal[1]

PROJECT_PROMOTION_POSTGRES_SCHEMA_MANIFEST_SCHEMA_VERSION_VALUES: set[
    ProjectPromotionPostgresSchemaManifestSchemaVersion
] = {
    1,
}


def check_project_promotion_postgres_schema_manifest_schema_version(
    value: int,
) -> ProjectPromotionPostgresSchemaManifestSchemaVersion:
    if value in PROJECT_PROMOTION_POSTGRES_SCHEMA_MANIFEST_SCHEMA_VERSION_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_PROMOTION_POSTGRES_SCHEMA_MANIFEST_SCHEMA_VERSION_VALUES!r}"
    )
