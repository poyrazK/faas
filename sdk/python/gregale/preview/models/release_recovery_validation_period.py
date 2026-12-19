from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

T = TypeVar("T", bound="ReleaseRecoveryValidationPeriod")


@_attrs_define
class ReleaseRecoveryValidationPeriod:
    """Release recovery validation period."""

    from_: datetime.datetime
    until: datetime.datetime
    entrants: int
    reached_step: int
    """Accounts that reached the step before the one they missed."""
    completed: int
    """Accounts that completed the missed step in the conversion window."""
    hit_path: int
    """Accounts whose next event matched the original drop-off path (in ReleaseRecoveryValidationPeriod)."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        entrants = self.entrants

        reached_step = self.reached_step

        completed = self.completed

        hit_path = self.hit_path

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "entrants": entrants,
                "reached_step": reached_step,
                "completed": completed,
                "hit_path": hit_path,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        entrants = d.pop("entrants")

        reached_step = d.pop("reached_step")

        completed = d.pop("completed")

        hit_path = d.pop("hit_path")

        release_recovery_validation_period = cls(
            from_=from_,
            until=until,
            entrants=entrants,
            reached_step=reached_step,
            completed=completed,
            hit_path=hit_path,
        )

        release_recovery_validation_period.additional_properties = d
        return release_recovery_validation_period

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
