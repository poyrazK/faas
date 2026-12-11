from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

if TYPE_CHECKING:
    from ..models.cache_saved_check import CacheSavedCheck


T = TypeVar("T", bound="CacheRefreshSaveCheckResult")


@_attrs_define
class CacheRefreshSaveCheckResult:
    """The saved check and whether updating its expected version requires confirmation."""

    check: CacheSavedCheck
    """A saved cache inspection and its most recent recorded observation."""
    confirmation_required: bool
    """When true, compare and explicitly confirm an update to the returned check."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        check = self.check.to_dict()

        confirmation_required = self.confirmation_required

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "check": check,
                "confirmation_required": confirmation_required,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_saved_check import CacheSavedCheck

        d = dict(src_dict)
        check = CacheSavedCheck.from_dict(d.pop("check"))

        confirmation_required = d.pop("confirmation_required")

        cache_refresh_save_check_result = cls(
            check=check,
            confirmation_required=confirmation_required,
        )

        cache_refresh_save_check_result.additional_properties = d
        return cache_refresh_save_check_result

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
