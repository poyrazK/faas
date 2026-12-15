from typing import Literal

ReleaseEventRoutingHandlerFollowupPreviewItemReason = Literal[
    "already_replayed", "outcome_not_retryable", "receipt_unavailable", "replay_unavailable", "target_unavailable"
]

RELEASE_EVENT_ROUTING_HANDLER_FOLLOWUP_PREVIEW_ITEM_REASON_VALUES: set[
    ReleaseEventRoutingHandlerFollowupPreviewItemReason
] = {
    "already_replayed",
    "outcome_not_retryable",
    "receipt_unavailable",
    "replay_unavailable",
    "target_unavailable",
}


def check_release_event_routing_handler_followup_preview_item_reason(
    value: str,
) -> ReleaseEventRoutingHandlerFollowupPreviewItemReason:
    if value in RELEASE_EVENT_ROUTING_HANDLER_FOLLOWUP_PREVIEW_ITEM_REASON_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_EVENT_ROUTING_HANDLER_FOLLOWUP_PREVIEW_ITEM_REASON_VALUES!r}"
    )
