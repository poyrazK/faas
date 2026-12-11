from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.preview_url_inspection_method import PreviewURLInspectionMethod, check_preview_url_inspection_method
from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewURLInspection")


@_attrs_define
class PreviewURLInspection:
    """Select a private preview workload and an app-relative request to inspect."""

    url: str
    """Gregale preview URL including the route or exact dashboard preview deployment link."""
    path: str | Unset = UNSET
    """App-relative route when using an exact dashboard preview deployment link."""
    method: PreviewURLInspectionMethod | Unset = "GET"
    trace: bool | Unset = UNSET
    """Capture request diagnostics when issuing the preview URL check."""
    allowed_workload_app_ids: list[str] | Unset = UNSET
    """Optional app UUIDs restricting the preview root and inspected workload."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        url = self.url

        path = self.path

        method: str | Unset = UNSET
        if not isinstance(self.method, Unset):
            method = self.method

        trace = self.trace

        allowed_workload_app_ids: list[str] | Unset = UNSET
        if not isinstance(self.allowed_workload_app_ids, Unset):
            allowed_workload_app_ids = self.allowed_workload_app_ids

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "url": url,
            }
        )
        if path is not UNSET:
            field_dict["path"] = path
        if method is not UNSET:
            field_dict["method"] = method
        if trace is not UNSET:
            field_dict["trace"] = trace
        if allowed_workload_app_ids is not UNSET:
            field_dict["allowed_workload_app_ids"] = allowed_workload_app_ids

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        url = d.pop("url")

        path = d.pop("path", UNSET)

        _method = d.pop("method", UNSET)
        method: PreviewURLInspectionMethod | Unset
        if isinstance(_method, Unset):
            method = UNSET
        else:
            method = check_preview_url_inspection_method(_method)

        trace = d.pop("trace", UNSET)

        allowed_workload_app_ids = cast(list[str], d.pop("allowed_workload_app_ids", UNSET))

        preview_url_inspection = cls(
            url=url,
            path=path,
            method=method,
            trace=trace,
            allowed_workload_app_ids=allowed_workload_app_ids,
        )

        preview_url_inspection.additional_properties = d
        return preview_url_inspection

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
