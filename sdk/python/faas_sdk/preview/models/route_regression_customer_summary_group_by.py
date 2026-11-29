from enum import Enum


class RouteRegressionCustomerSummaryGroupBy(str, Enum):
    CONSUMER = "consumer"
    TENANT = "tenant"

    def __str__(self) -> str:
        return str(self.value)
