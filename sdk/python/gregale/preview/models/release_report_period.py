from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseReportPeriod")


@_attrs_define
class ReleaseReportPeriod:
    """Releases that first took production traffic in a period."""

    releases: int
    failed: int
    """Releases rolled back, or aborted after they took traffic."""
    releases_per_week: float
    failure_percent: float | Unset = UNSET
    """Absent without releases."""
    recovery_seconds: int | Unset = UNSET
    """Median time from a failed release's first traffic until it was taken back."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        releases = self.releases

        failed = self.failed

        releases_per_week = self.releases_per_week

        failure_percent = self.failure_percent

        recovery_seconds = self.recovery_seconds

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "releases": releases,
                "failed": failed,
                "releases_per_week": releases_per_week,
            }
        )
        if failure_percent is not UNSET:
            field_dict["failure_percent"] = failure_percent
        if recovery_seconds is not UNSET:
            field_dict["recovery_seconds"] = recovery_seconds

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        releases = d.pop("releases")

        failed = d.pop("failed")

        releases_per_week = d.pop("releases_per_week")

        failure_percent = d.pop("failure_percent", UNSET)

        recovery_seconds = d.pop("recovery_seconds", UNSET)

        release_report_period = cls(
            releases=releases,
            failed=failed,
            releases_per_week=releases_per_week,
            failure_percent=failure_percent,
            recovery_seconds=recovery_seconds,
        )

        release_report_period.additional_properties = d
        return release_report_period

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
