from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.issue_browser_source_map_upload import IssueBrowserSourceMapUpload


T = TypeVar("T", bound="PublishIssueBrowserSourceMapsRequest")


@_attrs_define
class PublishIssueBrowserSourceMapsRequest:
    """Source maps to add to a deployment, at most 16 MiB in one request."""

    maps: list[IssueBrowserSourceMapUpload]
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        maps = []
        for maps_item_data in self.maps:
            maps_item = maps_item_data.to_dict()
            maps.append(maps_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "maps": maps,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.issue_browser_source_map_upload import IssueBrowserSourceMapUpload

        d = dict(src_dict)
        maps = []
        _maps = d.pop("maps")
        for maps_item_data in _maps:
            maps_item = IssueBrowserSourceMapUpload.from_dict(maps_item_data)

            maps.append(maps_item)

        publish_issue_browser_source_maps_request = cls(
            maps=maps,
        )

        publish_issue_browser_source_maps_request.additional_properties = d
        return publish_issue_browser_source_maps_request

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
