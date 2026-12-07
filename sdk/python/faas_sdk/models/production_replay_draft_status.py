from enum import Enum


class ProductionReplayDraftStatus(str, Enum):
    AWAITING_VERIFICATION = "awaiting_verification"
    BASE_CHANGED = "base_changed"
    COMMIT_CHANGED = "commit_changed"
    DRAFT_CHANGED = "draft_changed"
    FAILED = "failed"
    NOT_SUBMITTED = "not_submitted"
    PENDING_PREVIEW = "pending_preview"
    SUBMISSION_PENDING = "submission_pending"
    UNAVAILABLE = "unavailable"
    VERIFIED = "verified"
    VERIFYING = "verifying"
    WAITING_FOR_MERGE_RECORD = "waiting_for_merge_record"

    def __str__(self) -> str:
        return str(self.value)
