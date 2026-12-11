from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_diff_config_origin import ReleaseDiffConfigOrigin, check_release_diff_config_origin
from ..models.release_diff_key_change import ReleaseDiffKeyChange, check_release_diff_key_change
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseDiffKey")


@_attrs_define
class ReleaseDiffKey:
    """A configuration key that differs; values are never included."""

    key: str
    change: ReleaseDiffKeyChange
    from_origin: ReleaseDiffConfigOrigin | Unset = UNSET
    """Where the effective configuration key was supplied."""
    to_origin: ReleaseDiffConfigOrigin | Unset = UNSET
    """Where the effective configuration key was supplied."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        change: str = self.change

        from_origin: str | Unset = UNSET
        if not isinstance(self.from_origin, Unset):
            from_origin = self.from_origin

        to_origin: str | Unset = UNSET
        if not isinstance(self.to_origin, Unset):
            to_origin = self.to_origin

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "change": change,
            }
        )
        if from_origin is not UNSET:
            field_dict["from_origin"] = from_origin
        if to_origin is not UNSET:
            field_dict["to_origin"] = to_origin

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        key = d.pop("key")

        change = check_release_diff_key_change(d.pop("change"))

        _from_origin = d.pop("from_origin", UNSET)
        from_origin: ReleaseDiffConfigOrigin | Unset
        if isinstance(_from_origin, Unset):
            from_origin = UNSET
        else:
            from_origin = check_release_diff_config_origin(_from_origin)

        _to_origin = d.pop("to_origin", UNSET)
        to_origin: ReleaseDiffConfigOrigin | Unset
        if isinstance(_to_origin, Unset):
            to_origin = UNSET
        else:
            to_origin = check_release_diff_config_origin(_to_origin)

        release_diff_key = cls(
            key=key,
            change=change,
            from_origin=from_origin,
            to_origin=to_origin,
        )

        release_diff_key.additional_properties = d
        return release_diff_key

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
