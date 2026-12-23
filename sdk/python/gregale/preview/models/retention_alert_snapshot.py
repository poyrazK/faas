from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.retention_alert_snapshot_period import RetentionAlertSnapshotPeriod, check_retention_alert_snapshot_period
from ..models.retention_alert_snapshot_transition import (
    RetentionAlertSnapshotTransition,
    check_retention_alert_snapshot_transition,
)
from ..models.retention_alert_snapshot_unit import RetentionAlertSnapshotUnit, check_retention_alert_snapshot_unit
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.insight_step_request import InsightStepRequest
    from ..models.retention_alert_cohort import RetentionAlertCohort
    from ..models.retention_alert_follow_up import RetentionAlertFollowUp
    from ..models.retention_alert_segments import RetentionAlertSegments
    from ..models.saved_insight_alert import SavedInsightAlert


T = TypeVar("T", bound="RetentionAlertSnapshot")


@_attrs_define
class RetentionAlertSnapshot:
    """Retention alert snapshot."""

    id: UUID
    occurred_at: datetime.datetime
    report_name: str
    alert: SavedInsightAlert
    """Checks a saved insight against a fixed threshold or compares completed periods for funnel conversion or
    retention."""
    unit: RetentionAlertSnapshotUnit
    period: RetentionAlertSnapshotPeriod
    checkpoint: int
    """The numbered retention day or week evaluated."""
    current: RetentionAlertCohort
    """Retention alert cohort."""
    previous: RetentionAlertCohort
    """Retention alert cohort."""
    drop: float
    """Previous retention rate minus current rate."""
    transition: RetentionAlertSnapshotTransition | Unset = UNSET
    segments: RetentionAlertSegments | Unset = UNSET
    """Entry-event property breakdown saved at the time of the breach. Positive effects add to the overall drop."""
    missed_accounts_captured: bool | Unset = UNSET
    """Whether missed accounts were saved for the latest cohort's segments."""
    return_step: InsightStepRequest | Unset = UNSET
    """A funnel or retention step: an event and property values its events must carry."""
    follow_ups: list[RetentionAlertFollowUp] | Unset = UNSET
    can_notify_missed_target: bool | Unset = UNSET
    """Whether the source retention report has channels configured for alerts."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        occurred_at = self.occurred_at.isoformat()

        report_name = self.report_name

        alert = self.alert.to_dict()

        unit: str = self.unit

        period: str = self.period

        checkpoint = self.checkpoint

        current = self.current.to_dict()

        previous = self.previous.to_dict()

        drop = self.drop

        transition: str | Unset = UNSET
        if not isinstance(self.transition, Unset):
            transition = self.transition

        segments: dict[str, Any] | Unset = UNSET
        if not isinstance(self.segments, Unset):
            segments = self.segments.to_dict()

        missed_accounts_captured = self.missed_accounts_captured

        return_step: dict[str, Any] | Unset = UNSET
        if not isinstance(self.return_step, Unset):
            return_step = self.return_step.to_dict()

        follow_ups: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.follow_ups, Unset):
            follow_ups = []
            for follow_ups_item_data in self.follow_ups:
                follow_ups_item = follow_ups_item_data.to_dict()
                follow_ups.append(follow_ups_item)

        can_notify_missed_target = self.can_notify_missed_target

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "occurred_at": occurred_at,
                "report_name": report_name,
                "alert": alert,
                "unit": unit,
                "period": period,
                "checkpoint": checkpoint,
                "current": current,
                "previous": previous,
                "drop": drop,
            }
        )
        if transition is not UNSET:
            field_dict["transition"] = transition
        if segments is not UNSET:
            field_dict["segments"] = segments
        if missed_accounts_captured is not UNSET:
            field_dict["missed_accounts_captured"] = missed_accounts_captured
        if return_step is not UNSET:
            field_dict["return_step"] = return_step
        if follow_ups is not UNSET:
            field_dict["follow_ups"] = follow_ups
        if can_notify_missed_target is not UNSET:
            field_dict["can_notify_missed_target"] = can_notify_missed_target

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.insight_step_request import InsightStepRequest
        from ..models.retention_alert_cohort import RetentionAlertCohort
        from ..models.retention_alert_follow_up import RetentionAlertFollowUp
        from ..models.retention_alert_segments import RetentionAlertSegments
        from ..models.saved_insight_alert import SavedInsightAlert

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        occurred_at = datetime.datetime.fromisoformat(d.pop("occurred_at"))

        report_name = d.pop("report_name")

        alert = SavedInsightAlert.from_dict(d.pop("alert"))

        unit = check_retention_alert_snapshot_unit(d.pop("unit"))

        period = check_retention_alert_snapshot_period(d.pop("period"))

        checkpoint = d.pop("checkpoint")

        current = RetentionAlertCohort.from_dict(d.pop("current"))

        previous = RetentionAlertCohort.from_dict(d.pop("previous"))

        drop = d.pop("drop")

        _transition = d.pop("transition", UNSET)
        transition: RetentionAlertSnapshotTransition | Unset
        if isinstance(_transition, Unset):
            transition = UNSET
        else:
            transition = check_retention_alert_snapshot_transition(_transition)

        _segments = d.pop("segments", UNSET)
        segments: RetentionAlertSegments | Unset
        if isinstance(_segments, Unset):
            segments = UNSET
        else:
            segments = RetentionAlertSegments.from_dict(_segments)

        missed_accounts_captured = d.pop("missed_accounts_captured", UNSET)

        _return_step = d.pop("return_step", UNSET)
        return_step: InsightStepRequest | Unset
        if isinstance(_return_step, Unset):
            return_step = UNSET
        else:
            return_step = InsightStepRequest.from_dict(_return_step)

        _follow_ups = d.pop("follow_ups", UNSET)
        follow_ups: list[RetentionAlertFollowUp] | Unset = UNSET
        if _follow_ups is not UNSET:
            follow_ups = []
            for follow_ups_item_data in _follow_ups:
                follow_ups_item = RetentionAlertFollowUp.from_dict(follow_ups_item_data)

                follow_ups.append(follow_ups_item)

        can_notify_missed_target = d.pop("can_notify_missed_target", UNSET)

        retention_alert_snapshot = cls(
            id=id,
            occurred_at=occurred_at,
            report_name=report_name,
            alert=alert,
            unit=unit,
            period=period,
            checkpoint=checkpoint,
            current=current,
            previous=previous,
            drop=drop,
            transition=transition,
            segments=segments,
            missed_accounts_captured=missed_accounts_captured,
            return_step=return_step,
            follow_ups=follow_ups,
            can_notify_missed_target=can_notify_missed_target,
        )

        retention_alert_snapshot.additional_properties = d
        return retention_alert_snapshot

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
