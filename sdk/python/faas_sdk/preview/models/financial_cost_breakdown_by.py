from typing import Literal

FinancialCostBreakdownBy = Literal["creator", "deployer", "project"]

FINANCIAL_COST_BREAKDOWN_BY_VALUES: set[FinancialCostBreakdownBy] = {
    "creator",
    "deployer",
    "project",
}


def check_financial_cost_breakdown_by(value: str) -> FinancialCostBreakdownBy:
    if value in FINANCIAL_COST_BREAKDOWN_BY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {FINANCIAL_COST_BREAKDOWN_BY_VALUES!r}")
