from enum import Enum


class RouteRegressionRollbackStatus(str, Enum):
    INCONCLUSIVE = "inconclusive"
    RECOVERED = "recovered"
    STILL_REGRESSED = "still_regressed"
    WAITING = "waiting"

    def __str__(self) -> str:
        return str(self.value)
