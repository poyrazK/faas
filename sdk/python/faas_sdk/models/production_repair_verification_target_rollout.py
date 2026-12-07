from typing import Literal

ProductionRepairVerificationTargetRollout = Literal["balanced"]

PRODUCTION_REPAIR_VERIFICATION_TARGET_ROLLOUT_VALUES: set[ProductionRepairVerificationTargetRollout] = {
    "balanced",
}


def check_production_repair_verification_target_rollout(
    value: str,
) -> ProductionRepairVerificationTargetRollout:
    if value in PRODUCTION_REPAIR_VERIFICATION_TARGET_ROLLOUT_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {PRODUCTION_REPAIR_VERIFICATION_TARGET_ROLLOUT_VALUES!r}"
    )
