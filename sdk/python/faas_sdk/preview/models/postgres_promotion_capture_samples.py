from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresPromotionCaptureSamples")


@_attrs_define
class PostgresPromotionCaptureSamples:
    """Observed query sampling coverage used to decide whether comparisons are ready."""

    from_: datetime.datetime
    until: datetime.datetime
    observed_seconds: int
    observed_boots: int
    coverage_percent: float
    last_sample_at: datetime.datetime | Unset = UNSET
    observed_through: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from_ = self.from_.isoformat()

        until = self.until.isoformat()

        observed_seconds = self.observed_seconds

        observed_boots = self.observed_boots

        coverage_percent = self.coverage_percent

        last_sample_at: str | Unset = UNSET
        if not isinstance(self.last_sample_at, Unset):
            last_sample_at = self.last_sample_at.isoformat()

        observed_through: str | Unset = UNSET
        if not isinstance(self.observed_through, Unset):
            observed_through = self.observed_through.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "from": from_,
                "until": until,
                "observed_seconds": observed_seconds,
                "observed_boots": observed_boots,
                "coverage_percent": coverage_percent,
            }
        )
        if last_sample_at is not UNSET:
            field_dict["last_sample_at"] = last_sample_at
        if observed_through is not UNSET:
            field_dict["observed_through"] = observed_through

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        from_ = datetime.datetime.fromisoformat(d.pop("from"))

        until = datetime.datetime.fromisoformat(d.pop("until"))

        observed_seconds = d.pop("observed_seconds")

        observed_boots = d.pop("observed_boots")

        coverage_percent = d.pop("coverage_percent")

        _last_sample_at = d.pop("last_sample_at", UNSET)
        last_sample_at: datetime.datetime | Unset
        if isinstance(_last_sample_at, Unset):
            last_sample_at = UNSET
        else:
            last_sample_at = datetime.datetime.fromisoformat(_last_sample_at)

        _observed_through = d.pop("observed_through", UNSET)
        observed_through: datetime.datetime | Unset
        if isinstance(_observed_through, Unset):
            observed_through = UNSET
        else:
            observed_through = datetime.datetime.fromisoformat(_observed_through)

        postgres_promotion_capture_samples = cls(
            from_=from_,
            until=until,
            observed_seconds=observed_seconds,
            observed_boots=observed_boots,
            coverage_percent=coverage_percent,
            last_sample_at=last_sample_at,
            observed_through=observed_through,
        )

        postgres_promotion_capture_samples.additional_properties = d
        return postgres_promotion_capture_samples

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
