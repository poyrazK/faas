from enum import Enum


class RouteHealthCanaryImpactRouteStatus(str, Enum):
    INCREASE = "increase"
    INSUFFICIENT_SAMPLES = "insufficient_samples"
    NO_INCREASE = "no_increase"
    UNCERTAIN = "uncertain"

    def __str__(self) -> str:
        return str(self.value)
