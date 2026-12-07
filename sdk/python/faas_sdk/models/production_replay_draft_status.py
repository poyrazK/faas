from typing import Literal

ProductionReplayDraftStatus = Literal[
    "awaiting_verification",
    "base_changed",
    "commit_changed",
    "draft_changed",
    "failed",
    "not_submitted",
    "pending_preview",
    "submission_pending",
    "unavailable",
    "verified",
    "verifying",
    "waiting_for_merge_record",
]

PRODUCTION_REPLAY_DRAFT_STATUS_VALUES: set[ProductionReplayDraftStatus] = {
    "awaiting_verification",
    "base_changed",
    "commit_changed",
    "draft_changed",
    "failed",
    "not_submitted",
    "pending_preview",
    "submission_pending",
    "unavailable",
    "verified",
    "verifying",
    "waiting_for_merge_record",
}


def check_production_replay_draft_status(value: str) -> ProductionReplayDraftStatus:
    if value in PRODUCTION_REPLAY_DRAFT_STATUS_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {PRODUCTION_REPLAY_DRAFT_STATUS_VALUES!r}")
