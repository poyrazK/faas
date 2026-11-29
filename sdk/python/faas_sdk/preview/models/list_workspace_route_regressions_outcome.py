from enum import Enum


class ListWorkspaceRouteRegressionsOutcome(str, Enum):
    INCONCLUSIVE = "inconclusive"
    OPEN = "open"
    RECOVERED = "recovered"
    STILL_REGRESSED = "still_regressed"
    SUPERSEDED = "superseded"
    WAITING = "waiting"

    def __str__(self) -> str:
        return str(self.value)
