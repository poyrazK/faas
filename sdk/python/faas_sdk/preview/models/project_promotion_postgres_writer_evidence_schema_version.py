from typing import Literal

ProjectPromotionPostgresWriterEvidenceSchemaVersion = Literal[1]

PROJECT_PROMOTION_POSTGRES_WRITER_EVIDENCE_SCHEMA_VERSION_VALUES: set[
    ProjectPromotionPostgresWriterEvidenceSchemaVersion
] = {
    1,
}


def check_project_promotion_postgres_writer_evidence_schema_version(
    value: int,
) -> ProjectPromotionPostgresWriterEvidenceSchemaVersion:
    if value in PROJECT_PROMOTION_POSTGRES_WRITER_EVIDENCE_SCHEMA_VERSION_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PROJECT_PROMOTION_POSTGRES_WRITER_EVIDENCE_SCHEMA_VERSION_VALUES!r}"
    )
