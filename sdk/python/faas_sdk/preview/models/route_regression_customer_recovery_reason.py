from enum import Enum


class RouteRegressionCustomerRecoveryReason(str, Enum):
    GROUPING_CHANGED = "grouping_changed"
    WINDOW_UNAVAILABLE = "window_unavailable"

    def __str__(self) -> str:
        return str(self.value)
