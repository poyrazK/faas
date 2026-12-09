from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PostgresQueryComparisonWindow")


@_attrs_define
class PostgresQueryComparisonWindow:
    """The duration and sampling coverage used to normalize observed query metrics."""

    database_id: UUID
    enabled: bool
    since: datetime.datetime
    observed_seconds: int
    coverage_percent: float
    last_sample_at: datetime.datetime | Unset = UNSET
    observed_through: datetime.datetime | Unset = UNSET
    until: datetime.datetime | Unset = UNSET
    observed_boots: int | Unset = UNSET
    boot_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        database_id = str(self.database_id)

        enabled = self.enabled

        since = self.since.isoformat()

        observed_seconds = self.observed_seconds

        coverage_percent = self.coverage_percent

        last_sample_at: str | Unset = UNSET
        if not isinstance(self.last_sample_at, Unset):
            last_sample_at = self.last_sample_at.isoformat()

        observed_through: str | Unset = UNSET
        if not isinstance(self.observed_through, Unset):
            observed_through = self.observed_through.isoformat()

        until: str | Unset = UNSET
        if not isinstance(self.until, Unset):
            until = self.until.isoformat()

        observed_boots = self.observed_boots

        boot_at: str | Unset = UNSET
        if not isinstance(self.boot_at, Unset):
            boot_at = self.boot_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "database_id": database_id,
                "enabled": enabled,
                "since": since,
                "observed_seconds": observed_seconds,
                "coverage_percent": coverage_percent,
            }
        )
        if last_sample_at is not UNSET:
            field_dict["last_sample_at"] = last_sample_at
        if observed_through is not UNSET:
            field_dict["observed_through"] = observed_through
        if until is not UNSET:
            field_dict["until"] = until
        if observed_boots is not UNSET:
            field_dict["observed_boots"] = observed_boots
        if boot_at is not UNSET:
            field_dict["boot_at"] = boot_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        database_id = UUID(d.pop("database_id"))

        enabled = d.pop("enabled")

        since = datetime.datetime.fromisoformat(d.pop("since"))

        observed_seconds = d.pop("observed_seconds")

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

        _until = d.pop("until", UNSET)
        until: datetime.datetime | Unset
        if isinstance(_until, Unset):
            until = UNSET
        else:
            until = datetime.datetime.fromisoformat(_until)

        observed_boots = d.pop("observed_boots", UNSET)

        _boot_at = d.pop("boot_at", UNSET)
        boot_at: datetime.datetime | Unset
        if isinstance(_boot_at, Unset):
            boot_at = UNSET
        else:
            boot_at = datetime.datetime.fromisoformat(_boot_at)

        postgres_query_comparison_window = cls(
            database_id=database_id,
            enabled=enabled,
            since=since,
            observed_seconds=observed_seconds,
            coverage_percent=coverage_percent,
            last_sample_at=last_sample_at,
            observed_through=observed_through,
            until=until,
            observed_boots=observed_boots,
            boot_at=boot_at,
        )

        postgres_query_comparison_window.additional_properties = d
        return postgres_query_comparison_window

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
