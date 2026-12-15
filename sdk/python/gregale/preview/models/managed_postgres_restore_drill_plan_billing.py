from typing import Literal

ManagedPostgresRestoreDrillPlanBilling = Literal["standard_branch_usage"]

MANAGED_POSTGRES_RESTORE_DRILL_PLAN_BILLING_VALUES: set[ManagedPostgresRestoreDrillPlanBilling] = {
    "standard_branch_usage",
}


def check_managed_postgres_restore_drill_plan_billing(value: str) -> ManagedPostgresRestoreDrillPlanBilling:
    if value in MANAGED_POSTGRES_RESTORE_DRILL_PLAN_BILLING_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {MANAGED_POSTGRES_RESTORE_DRILL_PLAN_BILLING_VALUES!r}"
    )
