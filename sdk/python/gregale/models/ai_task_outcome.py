from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define

from ..models.ai_task_outcome_status import AITaskOutcomeStatus, check_ai_task_outcome_status
from ..types import UNSET, Unset

T = TypeVar("T", bound="AITaskOutcome")


@_attrs_define
class AITaskOutcome:
    """Reported outcome of one task."""

    event_id: UUID
    status: AITaskOutcomeStatus
    quality_passed: bool | Unset = UNSET
    """Required only for a completed task."""

    def to_dict(self) -> dict[str, Any]:
        event_id = str(self.event_id)

        status: str = self.status

        quality_passed = self.quality_passed

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "event_id": event_id,
                "status": status,
            }
        )
        if quality_passed is not UNSET:
            field_dict["quality_passed"] = quality_passed

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        event_id = UUID(d.pop("event_id"))

        status = check_ai_task_outcome_status(d.pop("status"))

        quality_passed = d.pop("quality_passed", UNSET)

        ai_task_outcome = cls(
            event_id=event_id,
            status=status,
            quality_passed=quality_passed,
        )

        return ai_task_outcome
