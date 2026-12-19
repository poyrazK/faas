from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.funnel_alert_history_entry_transition import (
    FunnelAlertHistoryEntryTransition,
    check_funnel_alert_history_entry_transition,
)

T = TypeVar("T", bound="FunnelAlertHistoryEntry")


@_attrs_define
class FunnelAlertHistoryEntry:
    """Funnel alert history entry."""

    id: UUID
    occurred_at: datetime.datetime
    transition: FunnelAlertHistoryEntryTransition
    drop: float
    """Previous conversion minus current conversion as a fraction."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        occurred_at = self.occurred_at.isoformat()

        transition: str = self.transition

        drop = self.drop

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "occurred_at": occurred_at,
                "transition": transition,
                "drop": drop,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        occurred_at = datetime.datetime.fromisoformat(d.pop("occurred_at"))

        transition = check_funnel_alert_history_entry_transition(d.pop("transition"))

        drop = d.pop("drop")

        funnel_alert_history_entry = cls(
            id=id,
            occurred_at=occurred_at,
            transition=transition,
            drop=drop,
        )

        funnel_alert_history_entry.additional_properties = d
        return funnel_alert_history_entry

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
