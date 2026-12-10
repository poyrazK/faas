from typing import Literal

PostgresMigrationTrafficCoverageAnalysisCode = Literal["traffic_analysis_truncated", "traffic_analysis_unavailable"]

POSTGRES_MIGRATION_TRAFFIC_COVERAGE_ANALYSIS_CODE_VALUES: set[PostgresMigrationTrafficCoverageAnalysisCode] = {
    "traffic_analysis_truncated",
    "traffic_analysis_unavailable",
}


def check_postgres_migration_traffic_coverage_analysis_code(value: str) -> PostgresMigrationTrafficCoverageAnalysisCode:
    if value in POSTGRES_MIGRATION_TRAFFIC_COVERAGE_ANALYSIS_CODE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_MIGRATION_TRAFFIC_COVERAGE_ANALYSIS_CODE_VALUES!r}"
    )
