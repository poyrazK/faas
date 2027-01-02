from typing import Literal

FinancialBudgetMeterAmountMeter = Literal[
    "compute", "egress", "managed_postgres", "models", "object_storage", "provider_models"
]

FINANCIAL_BUDGET_METER_AMOUNT_METER_VALUES: set[FinancialBudgetMeterAmountMeter] = {
    "compute",
    "egress",
    "managed_postgres",
    "models",
    "object_storage",
    "provider_models",
}


def check_financial_budget_meter_amount_meter(value: str) -> FinancialBudgetMeterAmountMeter:
    if value in FINANCIAL_BUDGET_METER_AMOUNT_METER_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {FINANCIAL_BUDGET_METER_AMOUNT_METER_VALUES!r}")
