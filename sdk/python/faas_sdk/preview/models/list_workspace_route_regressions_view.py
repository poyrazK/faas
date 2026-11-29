from enum import Enum


class ListWorkspaceRouteRegressionsView(str, Enum):
    HISTORY = "history"
    OPEN = "open"

    def __str__(self) -> str:
        return str(self.value)
