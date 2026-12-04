from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.cache_inspect_request import CacheInspectRequest


T = TypeVar("T", bound="CacheSavedCheckRequest")


@_attrs_define
class CacheSavedCheckRequest:
    """An active cache rule and concrete URL to save for later inspection."""

    rule_id: str
    """The app's active cache rule for this URL."""
    inspection: CacheInspectRequest
    """The public URL to inspect without contacting the application."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        rule_id = self.rule_id

        inspection = self.inspection.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "rule_id": rule_id,
                "inspection": inspection,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_inspect_request import CacheInspectRequest

        d = dict(src_dict)
        rule_id = d.pop("rule_id")

        inspection = CacheInspectRequest.from_dict(d.pop("inspection"))

        cache_saved_check_request = cls(
            rule_id=rule_id,
            inspection=inspection,
        )

        cache_saved_check_request.additional_properties = d
        return cache_saved_check_request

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
