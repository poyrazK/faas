from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.retention_follow_up_baseline import RetentionFollowUpBaseline
    from ..models.retention_follow_up_progress import RetentionFollowUpProgress


T = TypeVar("T", bound="RetentionAlertFollowUp")


@_attrs_define
class RetentionAlertFollowUp:
    """A saved follow-up cohort linked to this alert, with its result when closeout has finished."""

    cohort_id: UUID
    name: str
    until: datetime.datetime
    """Exclusive end of the follow-up window."""
    target_return_rate_bps: int | Unset = UNSET
    """Optional return rate target in basis points."""
    result: RetentionFollowUpProgress | Unset = UNSET
    """Retention follow up progress."""
    earlier_follow_ups: list[RetentionFollowUpBaseline] | Unset = UNSET
    """Earlier finalized follow-ups for this report with the same segment, return event and filters, and window
    length. Most recent first."""
    later_follow_ups: list[RetentionFollowUpBaseline] | Unset = UNSET
    """Later finalized follow-ups for this report with the same segment, return event and filters, and window
    length. Earliest first."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        cohort_id = str(self.cohort_id)

        name = self.name

        until = self.until.isoformat()

        target_return_rate_bps = self.target_return_rate_bps

        result: dict[str, Any] | Unset = UNSET
        if not isinstance(self.result, Unset):
            result = self.result.to_dict()

        earlier_follow_ups: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.earlier_follow_ups, Unset):
            earlier_follow_ups = []
            for earlier_follow_ups_item_data in self.earlier_follow_ups:
                earlier_follow_ups_item = earlier_follow_ups_item_data.to_dict()
                earlier_follow_ups.append(earlier_follow_ups_item)

        later_follow_ups: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.later_follow_ups, Unset):
            later_follow_ups = []
            for later_follow_ups_item_data in self.later_follow_ups:
                later_follow_ups_item = later_follow_ups_item_data.to_dict()
                later_follow_ups.append(later_follow_ups_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "cohort_id": cohort_id,
                "name": name,
                "until": until,
            }
        )
        if target_return_rate_bps is not UNSET:
            field_dict["target_return_rate_bps"] = target_return_rate_bps
        if result is not UNSET:
            field_dict["result"] = result
        if earlier_follow_ups is not UNSET:
            field_dict["earlier_follow_ups"] = earlier_follow_ups
        if later_follow_ups is not UNSET:
            field_dict["later_follow_ups"] = later_follow_ups

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.retention_follow_up_baseline import RetentionFollowUpBaseline
        from ..models.retention_follow_up_progress import RetentionFollowUpProgress

        d = dict(src_dict)
        cohort_id = UUID(d.pop("cohort_id"))

        name = d.pop("name")

        until = datetime.datetime.fromisoformat(d.pop("until"))

        target_return_rate_bps = d.pop("target_return_rate_bps", UNSET)

        _result = d.pop("result", UNSET)
        result: RetentionFollowUpProgress | Unset
        if isinstance(_result, Unset):
            result = UNSET
        else:
            result = RetentionFollowUpProgress.from_dict(_result)

        _earlier_follow_ups = d.pop("earlier_follow_ups", UNSET)
        earlier_follow_ups: list[RetentionFollowUpBaseline] | Unset = UNSET
        if _earlier_follow_ups is not UNSET:
            earlier_follow_ups = []
            for earlier_follow_ups_item_data in _earlier_follow_ups:
                earlier_follow_ups_item = RetentionFollowUpBaseline.from_dict(earlier_follow_ups_item_data)

                earlier_follow_ups.append(earlier_follow_ups_item)

        _later_follow_ups = d.pop("later_follow_ups", UNSET)
        later_follow_ups: list[RetentionFollowUpBaseline] | Unset = UNSET
        if _later_follow_ups is not UNSET:
            later_follow_ups = []
            for later_follow_ups_item_data in _later_follow_ups:
                later_follow_ups_item = RetentionFollowUpBaseline.from_dict(later_follow_ups_item_data)

                later_follow_ups.append(later_follow_ups_item)

        retention_alert_follow_up = cls(
            cohort_id=cohort_id,
            name=name,
            until=until,
            target_return_rate_bps=target_return_rate_bps,
            result=result,
            earlier_follow_ups=earlier_follow_ups,
            later_follow_ups=later_follow_ups,
        )

        retention_alert_follow_up.additional_properties = d
        return retention_alert_follow_up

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
