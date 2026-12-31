from typing import Literal

MigrationRiskEffect = Literal["breaks_serving_release", "locks_table"]

MIGRATION_RISK_EFFECT_VALUES: set[MigrationRiskEffect] = {
    "breaks_serving_release",
    "locks_table",
}


def check_migration_risk_effect(value: str) -> MigrationRiskEffect:
    if value in MIGRATION_RISK_EFFECT_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {MIGRATION_RISK_EFFECT_VALUES!r}")
