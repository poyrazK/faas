from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.cache_check_request_method import CacheCheckRequestMethod, check_cache_check_request_method
from ..types import UNSET, Unset

T = TypeVar("T", bound="CacheCheckRequest")


@_attrs_define
class CacheCheckRequest:
    """The hostname, path, and method for a live check of an enabled cache rule."""

    path: str
    """The concrete path and optional query string on the selected hostname."""
    host: str | Unset = UNSET
    """The app's Gregale hostname or a verified custom domain attached to the app. Defaults to the Gregale
    hostname."""
    method: CacheCheckRequestMethod | Unset = "GET"
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        host = self.host

        method: str | Unset = UNSET
        if not isinstance(self.method, Unset):
            method = self.method

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
            }
        )
        if host is not UNSET:
            field_dict["host"] = host
        if method is not UNSET:
            field_dict["method"] = method

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        path = d.pop("path")

        host = d.pop("host", UNSET)

        _method = d.pop("method", UNSET)
        method: CacheCheckRequestMethod | Unset
        if isinstance(_method, Unset):
            method = UNSET
        else:
            method = check_cache_check_request_method(_method)

        cache_check_request = cls(
            path=path,
            host=host,
            method=method,
        )

        cache_check_request.additional_properties = d
        return cache_check_request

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
