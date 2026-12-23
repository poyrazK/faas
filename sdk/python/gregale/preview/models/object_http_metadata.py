from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="ObjectHTTPMetadata")


@_attrs_define
class ObjectHTTPMetadata:
    """Stored HTTP metadata of the selected revision. Missing fields have no stored value."""

    content_type: str | Unset = UNSET
    cache_control: str | Unset = UNSET
    content_disposition: str | Unset = UNSET
    content_encoding: str | Unset = UNSET
    content_language: str | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        content_type = self.content_type

        cache_control = self.cache_control

        content_disposition = self.content_disposition

        content_encoding = self.content_encoding

        content_language = self.content_language

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if content_type is not UNSET:
            field_dict["content_type"] = content_type
        if cache_control is not UNSET:
            field_dict["cache_control"] = cache_control
        if content_disposition is not UNSET:
            field_dict["content_disposition"] = content_disposition
        if content_encoding is not UNSET:
            field_dict["content_encoding"] = content_encoding
        if content_language is not UNSET:
            field_dict["content_language"] = content_language

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        content_type = d.pop("content_type", UNSET)

        cache_control = d.pop("cache_control", UNSET)

        content_disposition = d.pop("content_disposition", UNSET)

        content_encoding = d.pop("content_encoding", UNSET)

        content_language = d.pop("content_language", UNSET)

        object_http_metadata = cls(
            content_type=content_type,
            cache_control=cache_control,
            content_disposition=content_disposition,
            content_encoding=content_encoding,
            content_language=content_language,
        )

        object_http_metadata.additional_properties = d
        return object_http_metadata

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
