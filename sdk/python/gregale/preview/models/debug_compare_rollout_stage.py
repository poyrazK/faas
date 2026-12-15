from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="DebugCompareRolloutStage")


@_attrs_define
class DebugCompareRolloutStage:
    """A recorded canary step with its target traffic share and times."""

    id: UUID
    step: int
    target_traffic_percent: int
    started_at: datetime.datetime
    ended_at: datetime.datetime | Unset = UNSET
    """Exclusive end of the recorded traffic split. Omitted while it remains active."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        step = self.step

        target_traffic_percent = self.target_traffic_percent

        started_at = self.started_at.isoformat()

        ended_at: str | Unset = UNSET
        if not isinstance(self.ended_at, Unset):
            ended_at = self.ended_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "step": step,
                "target_traffic_percent": target_traffic_percent,
                "started_at": started_at,
            }
        )
        if ended_at is not UNSET:
            field_dict["ended_at"] = ended_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        id = UUID(d.pop("id"))

        step = d.pop("step")

        target_traffic_percent = d.pop("target_traffic_percent")

        started_at = datetime.datetime.fromisoformat(d.pop("started_at"))

        _ended_at = d.pop("ended_at", UNSET)
        ended_at: datetime.datetime | Unset
        if isinstance(_ended_at, Unset):
            ended_at = UNSET
        else:
            ended_at = datetime.datetime.fromisoformat(_ended_at)

        debug_compare_rollout_stage = cls(
            id=id,
            step=step,
            target_traffic_percent=target_traffic_percent,
            started_at=started_at,
            ended_at=ended_at,
        )

        debug_compare_rollout_stage.additional_properties = d
        return debug_compare_rollout_stage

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
