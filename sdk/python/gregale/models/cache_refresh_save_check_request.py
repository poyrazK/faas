from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.cache_saved_check_version_confirmation import CacheSavedCheckVersionConfirmation


T = TypeVar("T", bound="CacheRefreshSaveCheckRequest")


@_attrs_define
class CacheRefreshSaveCheckRequest:
    """Selection and optional version confirmation for saving a published route."""

    path: str
    """The exact path from the receipt to store as a saved check."""
    confirm_update: CacheSavedCheckVersionConfirmation | Unset = UNSET
    """Identifies the saved check and expected version the caller reviewed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        path = self.path

        confirm_update: dict[str, Any] | Unset = UNSET
        if not isinstance(self.confirm_update, Unset):
            confirm_update = self.confirm_update.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "path": path,
            }
        )
        if confirm_update is not UNSET:
            field_dict["confirm_update"] = confirm_update

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_saved_check_version_confirmation import CacheSavedCheckVersionConfirmation

        d = dict(src_dict)
        path = d.pop("path")

        _confirm_update = d.pop("confirm_update", UNSET)
        confirm_update: CacheSavedCheckVersionConfirmation | Unset
        if isinstance(_confirm_update, Unset):
            confirm_update = UNSET
        else:
            confirm_update = CacheSavedCheckVersionConfirmation.from_dict(_confirm_update)

        cache_refresh_save_check_request = cls(
            path=path,
            confirm_update=confirm_update,
        )

        cache_refresh_save_check_request.additional_properties = d
        return cache_refresh_save_check_request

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
