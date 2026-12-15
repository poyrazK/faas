from typing import Literal

GetFinancialCostsBy = Literal["creator", "deployer", "project"]

GET_FINANCIAL_COSTS_BY_VALUES: set[GetFinancialCostsBy] = {
    "creator",
    "deployer",
    "project",
}


def check_get_financial_costs_by(value: str) -> GetFinancialCostsBy:
    if value in GET_FINANCIAL_COSTS_BY_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {GET_FINANCIAL_COSTS_BY_VALUES!r}")
