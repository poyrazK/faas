from enum import Enum


class PromotionRepairSubmissionStatus(str, Enum):
    DRAFT_REGISTERED = "draft_registered"
    PUBLICATION_PENDING = "publication_pending"
    REVIEW = "review"

    def __str__(self) -> str:
        return str(self.value)
