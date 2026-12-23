from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.funnel_alert_history_entry_transition import (
    FunnelAlertHistoryEntryTransition,
    check_funnel_alert_history_entry_transition,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.funnel_alert_release_timeline import FunnelAlertReleaseTimeline
    from ..models.insight_funnel_period_comparison import InsightFunnelPeriodComparison
    from ..models.insight_funnel_request import InsightFunnelRequest
    from ..models.saved_insight_alert import SavedInsightAlert


T = TypeVar("T", bound="FunnelAlertSnapshot")


@_attrs_define
class FunnelAlertSnapshot:
    """The saved comparison and alert rule evaluated at a transition."""

    id: UUID
    occurred_at: datetime.datetime
    transition: FunnelAlertHistoryEntryTransition
    drop: float
    """Previous conversion minus current conversion as a fraction."""
    report_name: str
    alert: SavedInsightAlert
    """Checks a saved insight against a fixed threshold or compares completed periods for funnel conversion or
    retention."""
    funnel: InsightFunnelRequest
    """A funnel query."""
    comparison: InsightFunnelPeriodComparison
    """Insight funnel period comparison."""
    release_timeline: FunnelAlertReleaseTimeline | Unset = UNSET
    """The most recent release activations and rollbacks captured for the comparison window, in chronological
    order."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        occurred_at = self.occurred_at.isoformat()

        transition: str = self.transition

        drop = self.drop

        report_name = self.report_name

        alert = self.alert.to_dict()

        funnel = self.funnel.to_dict()

        comparison = self.comparison.to_dict()

        release_timeline: dict[str, Any] | Unset = UNSET
        if not isinstance(self.release_timeline, Unset):
            release_timeline = self.release_timeline.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "occurred_at": occurred_at,
                "transition": transition,
                "drop": drop,
                "report_name": report_name,
                "alert": alert,
                "funnel": funnel,
                "comparison": comparison,
            }
        )
        if release_timeline is not UNSET:
            field_dict["release_timeline"] = release_timeline

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.funnel_alert_release_timeline import FunnelAlertReleaseTimeline
        from ..models.insight_funnel_period_comparison import InsightFunnelPeriodComparison
        from ..models.insight_funnel_request import InsightFunnelRequest
        from ..models.saved_insight_alert import SavedInsightAlert

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        occurred_at = datetime.datetime.fromisoformat(d.pop("occurred_at"))

        transition = check_funnel_alert_history_entry_transition(d.pop("transition"))

        drop = d.pop("drop")

        report_name = d.pop("report_name")

        alert = SavedInsightAlert.from_dict(d.pop("alert"))

        funnel = InsightFunnelRequest.from_dict(d.pop("funnel"))

        comparison = InsightFunnelPeriodComparison.from_dict(d.pop("comparison"))

        _release_timeline = d.pop("release_timeline", UNSET)
        release_timeline: FunnelAlertReleaseTimeline | Unset
        if isinstance(_release_timeline, Unset):
            release_timeline = UNSET
        else:
            release_timeline = FunnelAlertReleaseTimeline.from_dict(_release_timeline)

        funnel_alert_snapshot = cls(
            id=id,
            occurred_at=occurred_at,
            transition=transition,
            drop=drop,
            report_name=report_name,
            alert=alert,
            funnel=funnel,
            comparison=comparison,
            release_timeline=release_timeline,
        )

        funnel_alert_snapshot.additional_properties = d
        return funnel_alert_snapshot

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
