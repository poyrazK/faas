from typing import Literal

RolloutInvestigationReadyWebhookPayloadRepairLookupTool = Literal[
    "gregale_get_promotion_repair"
]

ROLLOUT_INVESTIGATION_READY_WEBHOOK_PAYLOAD_REPAIR_LOOKUP_TOOL_VALUES: set[
    RolloutInvestigationReadyWebhookPayloadRepairLookupTool
] = {
    "gregale_get_promotion_repair",
}


def check_rollout_investigation_ready_webhook_payload_repair_lookup_tool(
    value: str,
) -> RolloutInvestigationReadyWebhookPayloadRepairLookupTool:
    if value in ROLLOUT_INVESTIGATION_READY_WEBHOOK_PAYLOAD_REPAIR_LOOKUP_TOOL_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ROLLOUT_INVESTIGATION_READY_WEBHOOK_PAYLOAD_REPAIR_LOOKUP_TOOL_VALUES!r}"
    )
