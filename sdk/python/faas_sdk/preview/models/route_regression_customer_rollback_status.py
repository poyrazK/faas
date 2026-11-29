from enum import Enum


class RouteRegressionCustomerRollbackStatus(str, Enum):
    RECOVERED = "recovered"
    STILL_AFFECTED = "still_affected"
    UNVERIFIED = "unverified"

    def __str__(self) -> str:
        return str(self.value)
