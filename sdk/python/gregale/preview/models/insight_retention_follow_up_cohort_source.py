from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.insight_retention_follow_up_cohort_source_segment_kind import (
    InsightRetentionFollowUpCohortSourceSegmentKind,
    check_insight_retention_follow_up_cohort_source_segment_kind,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_step_request import InsightStepRequest


T = TypeVar("T", bound="InsightRetentionFollowUpCohortSource")


@_attrs_define
class InsightRetentionFollowUpCohortSource:
    """Insight retention follow up cohort source."""

    report_key: str
    report_name: str
    alert_id: UUID
    alert_at: datetime.datetime
    segment_index: int
    segment_property: str
    segment_kind: InsightRetentionFollowUpCohortSourceSegmentKind
    return_step: InsightStepRequest
    """A funnel or retention step: an event and property values its events must carry."""
    follow_up_days: int
    segment_value: str | Unset = UNSET
    target_return_rate_bps: int | Unset = UNSET
    """Optional return rate target fixed when the cohort is saved. One basis point is 0.01 percentage points."""
    notify_if_target_missed: bool | Unset = UNSET
    """Whether the follow-up sends a notification to the source alert's channels if its target is missed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        report_key = self.report_key

        report_name = self.report_name

        alert_id = str(self.alert_id)

        alert_at = self.alert_at.isoformat()

        segment_index = self.segment_index

        segment_property = self.segment_property

        segment_kind: str = self.segment_kind

        return_step = self.return_step.to_dict()

        follow_up_days = self.follow_up_days

        segment_value = self.segment_value

        target_return_rate_bps = self.target_return_rate_bps

        notify_if_target_missed = self.notify_if_target_missed

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "report_key": report_key,
                "report_name": report_name,
                "alert_id": alert_id,
                "alert_at": alert_at,
                "segment_index": segment_index,
                "segment_property": segment_property,
                "segment_kind": segment_kind,
                "return_step": return_step,
                "follow_up_days": follow_up_days,
            }
        )
        if segment_value is not UNSET:
            field_dict["segment_value"] = segment_value
        if target_return_rate_bps is not UNSET:
            field_dict["target_return_rate_bps"] = target_return_rate_bps
        if notify_if_target_missed is not UNSET:
            field_dict["notify_if_target_missed"] = notify_if_target_missed

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_step_request import InsightStepRequest

        d = dict(src_dict)
        report_key = d.pop("report_key")

        report_name = d.pop("report_name")

        alert_id = UUID(d.pop("alert_id"))

        alert_at = datetime.datetime.fromisoformat(d.pop("alert_at"))

        segment_index = d.pop("segment_index")

        segment_property = d.pop("segment_property")

        segment_kind = check_insight_retention_follow_up_cohort_source_segment_kind(d.pop("segment_kind"))

        return_step = InsightStepRequest.from_dict(d.pop("return_step"))

        follow_up_days = d.pop("follow_up_days")

        segment_value = d.pop("segment_value", UNSET)

        target_return_rate_bps = d.pop("target_return_rate_bps", UNSET)

        notify_if_target_missed = d.pop("notify_if_target_missed", UNSET)

        insight_retention_follow_up_cohort_source = cls(
            report_key=report_key,
            report_name=report_name,
            alert_id=alert_id,
            alert_at=alert_at,
            segment_index=segment_index,
            segment_property=segment_property,
            segment_kind=segment_kind,
            return_step=return_step,
            follow_up_days=follow_up_days,
            segment_value=segment_value,
            target_return_rate_bps=target_return_rate_bps,
            notify_if_target_missed=notify_if_target_missed,
        )

        insight_retention_follow_up_cohort_source.additional_properties = d
        return insight_retention_follow_up_cohort_source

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
