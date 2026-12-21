from typing import Literal

ManagedPostgresRestoreDrillScheduleBilling = Literal["standard_branch_usage"]

MANAGED_POSTGRES_RESTORE_DRILL_SCHEDULE_BILLING_VALUES: set[ManagedPostgresRestoreDrillScheduleBilling] = {
    "standard_branch_usage",
}


def check_managed_postgres_restore_drill_schedule_billing(value: str) -> ManagedPostgresRestoreDrillScheduleBilling:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_SCHEDULE_BILLING_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_SCHEDULE_BILLING_VALUES!r}"
    )
