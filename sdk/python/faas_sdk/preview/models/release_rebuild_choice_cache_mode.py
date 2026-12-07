from enum import Enum


class ReleaseRebuildChoiceCacheMode(str, Enum):
    BYPASS = "bypass"
    REUSE = "reuse"

    def __str__(self) -> str:
        return str(self.value)
