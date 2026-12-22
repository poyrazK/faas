from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="FunnelReleaseMonitor")


@_attrs_define
class FunnelReleaseMonitor:
    """Funnel release monitor."""

    report_key: str
    """Key of the saved production funnel."""
    channel_id: UUID
    """Notification channel owned by the account."""
    threshold: float
    """Absolute conversion-rate drop needed to notify."""
    min_entrants: int
    """Required entrants in each one-day period."""
    started_at: datetime.datetime
    """Only activations at or after this time are checked."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        report_key = self.report_key

        channel_id = str(self.channel_id)

        threshold = self.threshold

        min_entrants = self.min_entrants

        started_at = self.started_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "report_key": report_key,
                "channel_id": channel_id,
                "threshold": threshold,
                "min_entrants": min_entrants,
                "started_at": started_at,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        report_key = d.pop("report_key")

        channel_id = UUID(d.pop("channel_id"))

        threshold = d.pop("threshold")

        min_entrants = d.pop("min_entrants")

        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        funnel_release_monitor = cls(
            report_key=report_key,
            channel_id=channel_id,
            threshold=threshold,
            min_entrants=min_entrants,
            started_at=started_at,
        )

        funnel_release_monitor.additional_properties = d
        return funnel_release_monitor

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
