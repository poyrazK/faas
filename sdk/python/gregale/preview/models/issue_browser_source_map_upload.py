from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.issue_browser_source_map_upload_map import IssueBrowserSourceMapUploadMap


T = TypeVar("T", bound="IssueBrowserSourceMapUpload")


@_attrs_define
class IssueBrowserSourceMapUpload:
    """The source map of one script a deployment serves."""

    path: str
    """Path that pages load the script from, without the host, such as /assets/app.js."""
    bundle_sha256: str
    """SHA-256 of the script file."""
    map_: IssueBrowserSourceMapUploadMap
    """Source Map v3 file, plain or in sections, at most 8 MiB without its source text."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        bundle_sha256 = self.bundle_sha256

        map_ = self.map_.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
                "bundle_sha256": bundle_sha256,
                "map": map_,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.issue_browser_source_map_upload_map import IssueBrowserSourceMapUploadMap

        d = dict(src_dict)
        path = d.pop("path")

        bundle_sha256 = d.pop("bundle_sha256")

        map_ = IssueBrowserSourceMapUploadMap.from_dict(d.pop("map"))

        issue_browser_source_map_upload = cls(
            path=path,
            bundle_sha256=bundle_sha256,
            map_=map_,
        )

        issue_browser_source_map_upload.additional_properties = d
        return issue_browser_source_map_upload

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
