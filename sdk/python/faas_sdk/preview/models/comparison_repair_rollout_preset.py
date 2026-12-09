from typing import Literal

ComparisonRepairRolloutPreset = Literal["balanced"]

COMPARISON_REPAIR_ROLLOUT_PRESET_VALUES: set[ComparisonRepairRolloutPreset] = {
    "balanced",
}


def check_comparison_repair_rollout_preset(value: str) -> ComparisonRepairRolloutPreset:
    if value in COMPARISON_REPAIR_ROLLOUT_PRESET_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {COMPARISON_REPAIR_ROLLOUT_PRESET_VALUES!r}")
