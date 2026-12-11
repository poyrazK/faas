from typing import Literal

CacheDeployPlanCanaryPreparationPolicy = Literal["hold", "regular_refresh"]

CACHE_DEPLOY_PLAN_CANARY_PREPARATION_POLICY_VALUES: set[CacheDeployPlanCanaryPreparationPolicy] = {
    "hold",
    "regular_refresh",
}


def check_cache_deploy_plan_canary_preparation_policy(value: str) -> CacheDeployPlanCanaryPreparationPolicy:
    if value in CACHE_DEPLOY_PLAN_CANARY_PREPARATION_POLICY_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {CACHE_DEPLOY_PLAN_CANARY_PREPARATION_POLICY_VALUES!r}"
    )
