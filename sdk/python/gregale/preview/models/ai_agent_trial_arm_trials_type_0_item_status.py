from typing import Literal

AIAgentTrialArmTrialsType0ItemStatus = Literal["failed", "inconclusive", "passed"]

AI_AGENT_TRIAL_ARM_TRIALS_TYPE_0_ITEM_STATUS_VALUES: set[AIAgentTrialArmTrialsType0ItemStatus] = {
    "failed",
    "inconclusive",
    "passed",
}


def check_ai_agent_trial_arm_trials_type_0_item_status(value: str) -> AIAgentTrialArmTrialsType0ItemStatus:
    if value in AI_AGENT_TRIAL_ARM_TRIALS_TYPE_0_ITEM_STATUS_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {AI_AGENT_TRIAL_ARM_TRIALS_TYPE_0_ITEM_STATUS_VALUES!r}"
    )
