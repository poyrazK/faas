from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresPromotionTimelineWindow")


@_attrs_define
class PostgresPromotionTimelineWindow:
    """The bounds and observation coverage for a promotion timeline interval."""

    start: datetime.datetime
    end: datetime.datetime
    coverage_percent: float | Unset = UNSET
    observed_boots: int | Unset = UNSET
    observed_through: datetime.datetime | Unset = UNSET
    boot_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        start = self.start.isoformat()

        end = self.end.isoformat()

        coverage_percent = self.coverage_percent

        observed_boots = self.observed_boots

        observed_through: str | Unset = UNSET
        if not isinstance(self.observed_through, Unset):
            observed_through = self.observed_through.isoformat()

        boot_at: str | Unset = UNSET
        if not isinstance(self.boot_at, Unset):
            boot_at = self.boot_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "start": start,
                "end": end,
            }
        )
        if coverage_percent is not UNSET:
            field_dict["coverage_percent"] = coverage_percent
        if observed_boots is not UNSET:
            field_dict["observed_boots"] = observed_boots
        if observed_through is not UNSET:
            field_dict["observed_through"] = observed_through
        if boot_at is not UNSET:
            field_dict["boot_at"] = boot_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        start = datetime.datetime.fromisoformat(d.pop("start"))

        end = datetime.datetime.fromisoformat(d.pop("end"))

        coverage_percent = d.pop("coverage_percent", UNSET)

        observed_boots = d.pop("observed_boots", UNSET)

        _observed_through = d.pop("observed_through", UNSET)
        observed_through: datetime.datetime | Unset
        if isinstance(_observed_through, Unset):
            observed_through = UNSET
        else:
            observed_through = datetime.datetime.fromisoformat(_observed_through)

        _boot_at = d.pop("boot_at", UNSET)
        boot_at: datetime.datetime | Unset
        if isinstance(_boot_at, Unset):
            boot_at = UNSET
        else:
            boot_at = datetime.datetime.fromisoformat(_boot_at)

        postgres_promotion_timeline_window = cls(
            start=start,
            end=end,
            coverage_percent=coverage_percent,
            observed_boots=observed_boots,
            observed_through=observed_through,
            boot_at=boot_at,
        )

        postgres_promotion_timeline_window.additional_properties = d
        return postgres_promotion_timeline_window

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
