from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_retention_capture_follow_up_days import (
    ReleaseRetentionCaptureFollowUpDays,
    check_release_retention_capture_follow_up_days,
)
from ..models.release_retention_capture_status import (
    ReleaseRetentionCaptureStatus,
    check_release_retention_capture_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_retention_target import ReleaseRetentionTarget


T = TypeVar("T", bound="ReleaseRetentionCapture")


@_attrs_define
class ReleaseRetentionCapture:
    """Release retention capture."""

    activation_id: UUID
    segment_index: int
    follow_up_days: ReleaseRetentionCaptureFollowUpDays
    ready_at: datetime.datetime
    """Expected date when all matched accounts finish follow-up."""
    status: ReleaseRetentionCaptureStatus
    reason: str | Unset = UNSET
    """Explanation when the comparison could not be saved."""
    target: ReleaseRetentionTarget | Unset = UNSET
    """Release retention target."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        activation_id = str(self.activation_id)

        segment_index = self.segment_index

        follow_up_days: int = self.follow_up_days

        ready_at = self.ready_at.isoformat()

        status: str = self.status

        reason = self.reason

        target: dict[str, Any] | Unset = UNSET
        if not isinstance(self.target, Unset):
            target = self.target.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "activation_id": activation_id,
                "segment_index": segment_index,
                "follow_up_days": follow_up_days,
                "ready_at": ready_at,
                "status": status,
            }
        )
        if reason is not UNSET:
            field_dict["reason"] = reason
        if target is not UNSET:
            field_dict["target"] = target

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_retention_target import ReleaseRetentionTarget

        d = dict(src_dict)
        activation_id = UUID(d.pop("activation_id"))

        segment_index = d.pop("segment_index")

        follow_up_days = check_release_retention_capture_follow_up_days(d.pop("follow_up_days"))

        ready_at = datetime.datetime.fromisoformat(d.pop("ready_at"))

        status = check_release_retention_capture_status(d.pop("status"))

        reason = d.pop("reason", UNSET)

        _target = d.pop("target", UNSET)
        target: ReleaseRetentionTarget | Unset
        if isinstance(_target, Unset):
            target = UNSET
        else:
            target = ReleaseRetentionTarget.from_dict(_target)

        release_retention_capture = cls(
            activation_id=activation_id,
            segment_index=segment_index,
            follow_up_days=follow_up_days,
            ready_at=ready_at,
            status=status,
            reason=reason,
            target=target,
        )

        release_retention_capture.additional_properties = d
        return release_retention_capture

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
