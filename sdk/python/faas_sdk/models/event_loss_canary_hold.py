from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="EventLossCanaryHold")


@_attrs_define
class EventLossCanaryHold:
    """An active cumulative event loss hold or the hold that led to automatic rollback."""

    started_at: datetime.datetime
    deadline_at: datetime.datetime
    predecessor_deployment_id: str | Unset = UNSET
    """The exact serving deployment recorded when the hold began."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        started_at = self.started_at.isoformat()

        deadline_at = self.deadline_at.isoformat()

        predecessor_deployment_id = self.predecessor_deployment_id

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "started_at": started_at,
                "deadline_at": deadline_at,
            }
        )
        if predecessor_deployment_id is not UNSET:
            field_dict["predecessor_deployment_id"] = predecessor_deployment_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        deadline_at = datetime.datetime.fromisoformat(d.pop("deadline_at"))

        predecessor_deployment_id = d.pop("predecessor_deployment_id", UNSET)

        event_loss_canary_hold = cls(
            started_at=started_at,
            deadline_at=deadline_at,
            predecessor_deployment_id=predecessor_deployment_id,
        )

        event_loss_canary_hold.additional_properties = d
        return event_loss_canary_hold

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
