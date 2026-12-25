from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.release_report_period import ReleaseReportPeriod


T = TypeVar("T", bound="ReleaseReportApp")


@_attrs_define
class ReleaseReportApp:
    """One app's share of a release report."""

    app: str
    current: ReleaseReportPeriod
    """Releases that first took production traffic in a period."""
    previous: ReleaseReportPeriod
    """Releases that first took production traffic in a period."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        current = self.current.to_dict()

        previous = self.previous.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "current": current,
                "previous": previous,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_report_period import ReleaseReportPeriod

        d = dict(src_dict)
        app = d.pop("app")

        current = ReleaseReportPeriod.from_dict(d.pop("current"))

        previous = ReleaseReportPeriod.from_dict(d.pop("previous"))

        release_report_app = cls(
            app=app,
            current=current,
            previous=previous,
        )

        release_report_app.additional_properties = d
        return release_report_app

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
